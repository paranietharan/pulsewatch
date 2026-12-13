package notifier

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
	contracts "pulsewatch-contracts"
)

type WebhookNotifier struct {
	client *http.Client
	guard  *contracts.URLGuard
}

type WebhookPayload struct {
	EventID         uuid.UUID  `json:"event_id"`
	EventType       string     `json:"event_type"` // incident.opened, incident.resolved
	IncidentID      uuid.UUID  `json:"incident_id"`
	MonitorID       uuid.UUID  `json:"monitor_id"`
	MonitorName     string     `json:"monitor_name"`
	TargetURL       string     `json:"target_url"`
	Status          string     `json:"status"` // OPEN, RESOLVED
	CauseSummary    string     `json:"cause_summary,omitempty"`
	StartedAt       time.Time  `json:"started_at"`
	ResolvedAt      *time.Time `json:"resolved_at,omitempty"`
	DurationSeconds *int       `json:"duration_seconds,omitempty"`
	Timestamp       time.Time  `json:"timestamp"`
}

// NewWebhookNotifier creates an SSRF-protected WebhookNotifier that blocks loopback, private, and cloud-metadata IPs.
func NewWebhookNotifier() *WebhookNotifier {
	return NewWebhookNotifierWithPolicy(false)
}

// NewWebhookNotifierWithPolicy creates a WebhookNotifier with explicit internal-network SSRF policy.
func NewWebhookNotifierWithPolicy(allowInternal bool) *WebhookNotifier {
	guard := contracts.NewURLGuard(allowInternal, 5)

	transport := &http.Transport{
		DialContext:         guard.SafeDialContext(5 * time.Second),
		TLSHandshakeTimeout: 5 * time.Second,
		MaxIdleConns:        50,
		IdleConnTimeout:     60 * time.Second,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
	}

	client := &http.Client{
		Transport:     transport,
		Timeout:       10 * time.Second,
		CheckRedirect: guard.SafeCheckRedirect,
	}

	return &WebhookNotifier{
		client: client,
		guard:  guard,
	}
}

// Deliver sends a signed webhook POST request with SSRF validation and bounded retry backoff.
func (wn *WebhookNotifier) Deliver(ctx context.Context, deliveryID uuid.UUID, targetURL, secret string, payload WebhookPayload) (status string, attempts int, lastErr error) {
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return "FAILED", 0, fmt.Errorf("failed to marshal webhook payload: %w", err)
	}

	guard := wn.guard
	if guard == nil {
		guard = contracts.NewURLGuard(false, 5)
	}
	if _, err := guard.ValidateTargetURL(targetURL); err != nil {
		return "FAILED", 1, fmt.Errorf("invalid webhook target URL: %w", err)
	}

	signature := computeHMACSHA256(payloadBytes, secret)

	const maxAttempts = 3
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		attempts = attempt
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewBuffer(payloadBytes))
		if err != nil {
			lastErr = err
			break
		}

		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "PulseWatch-Webhook/1.0")
		req.Header.Set("X-PulseWatch-Event", payload.EventType)
		req.Header.Set("X-PulseWatch-Delivery", deliveryID.String())
		if signature != "" {
			req.Header.Set("X-PulseWatch-Signature", "sha256="+signature)
		}

		resp, err := wn.client.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
			resp.Body.Close()

			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return "DELIVERED", attempt, nil
			}
			lastErr = fmt.Errorf("endpoint returned HTTP %d", resp.StatusCode)
		} else {
			lastErr = err
		}

		if attempt < maxAttempts {
			select {
			case <-ctx.Done():
				return "FAILED", attempt, ctx.Err()
			case <-time.After(time.Duration(attempt) * 500 * time.Millisecond):
			}
		}
	}

	return "FAILED", attempts, lastErr
}

func validateWebhookURL(raw string) error {
	_, err := contracts.NewURLGuard(false, 5).ValidateTargetURL(raw)
	return err
}

func computeHMACSHA256(payload []byte, secret string) string {
	if secret == "" {
		return ""
	}
	h := hmac.New(sha256.New, []byte(secret))
	h.Write(payload)
	return hex.EncodeToString(h.Sum(nil))
}
