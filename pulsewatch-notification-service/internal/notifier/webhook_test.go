package notifier

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestComputeHMACSHA256(t *testing.T) {
	secret := "super-secret-key-1234"
	payload := []byte(`{"event":"test"}`)

	sig := computeHMACSHA256(payload, secret)
	if sig == "" {
		t.Fatal("expected non-empty signature")
	}

	h := hmac.New(sha256.New, []byte(secret))
	h.Write(payload)
	expected := hex.EncodeToString(h.Sum(nil))

	if sig != expected {
		t.Fatalf("expected signature %s, got %s", expected, sig)
	}
}

func TestValidateWebhookURL_SSRFProtection(t *testing.T) {
	validURLs := []string{
		"https://example.com/webhook",
		"http://example.com:8080/hook",
	}
	for _, u := range validURLs {
		if err := validateWebhookURL(u); err != nil {
			t.Errorf("expected URL %s to be valid, got: %v", u, err)
		}
	}

	blockedURLs := []string{
		"http://localhost:9000/webhook",
		"http://127.0.0.1:8080/admin",
		"http://[::1]:8080/admin",
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.5/internal",
		"http://[64:ff9b::10.0.0.1]/hook",
		"ftp://example.com/webhook",
		"file:///etc/passwd",
		"javascript:alert(1)",
		"",
	}
	for _, u := range blockedURLs {
		if err := validateWebhookURL(u); err == nil {
			t.Errorf("expected SSRF/invalid URL %s to be blocked, got nil", u)
		}
	}
}

func TestWebhookDelivery_SuccessAndSSRFBlocking(t *testing.T) {
	receivedHeader := ""
	receivedSignature := ""

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedHeader = r.Header.Get("X-PulseWatch-Event")
		receivedSignature = r.Header.Get("X-PulseWatch-Signature")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"received":true}`))
	}))
	defer server.Close()

	payload := WebhookPayload{
		EventID:     uuid.New(),
		EventType:   "incident.opened",
		IncidentID:  uuid.New(),
		MonitorID:   uuid.New(),
		MonitorName: "Production App",
		TargetURL:   server.URL,
		Status:      "OPEN",
		Timestamp:   time.Now().UTC(),
	}

	// Default strict notifier blocks loopback httptest server
	strictWN := NewWebhookNotifier()
	st, _, err := strictWN.Deliver(context.Background(), uuid.New(), server.URL, "secret", payload)
	if err == nil || st != "FAILED" {
		t.Fatalf("expected strict WebhookNotifier to block loopback server, got status=%s err=%v", st, err)
	}

	// Explicit allowInternal=true delivers and signs payload
	devWN := NewWebhookNotifierWithPolicy(true)
	status, attempts, err := devWN.Deliver(context.Background(), uuid.New(), server.URL, "secret-webhook-key", payload)
	if err != nil {
		t.Fatalf("webhook deliver failed: %v", err)
	}
	if status != "DELIVERED" || attempts != 1 {
		t.Errorf("expected DELIVERED on attempt 1, got %s (%d)", status, attempts)
	}
	if receivedHeader != "incident.opened" || !strings.HasPrefix(receivedSignature, "sha256=") {
		t.Errorf("unexpected webhook headers: event=%q sig=%q", receivedHeader, receivedSignature)
	}
}

func TestEmailTemplates_HTMLEscapingAndHeaderSanitization(t *testing.T) {
	if got := sanitizeHeaderValue("Alert\r\nBcc: evil@example.com"); strings.ContainsAny(got, "\r\n") {
		t.Fatalf("CRLF was not stripped from header: %q", got)
	}

	rendered, err := renderTemplate(incidentOpenedTmpl, struct {
		MonitorName string
		MonitorURL  string
		Timestamp   string
		Cause       string
	}{
		MonitorName: `<script>alert("xss")</script>`,
		MonitorURL:  "https://example.com",
		Timestamp:   "now",
		Cause:       `<img src=x onerror=alert(1)>`,
	})
	if err != nil {
		t.Fatalf("render template failed: %v", err)
	}
	if strings.Contains(rendered, "<script>") || strings.Contains(rendered, "<img src=x") {
		t.Fatalf("expected HTML tags to be escaped, got: %s", rendered)
	}
}
