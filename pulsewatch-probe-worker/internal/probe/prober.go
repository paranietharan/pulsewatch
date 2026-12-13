package probe

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"os"
	"strings"
	"sync"
	"time"

	contracts "pulsewatch-contracts"
	"pulsewatch-probe-worker/internal/ssrf"
)

type (
	CheckJob    = contracts.CheckJob
	CheckResult = contracts.CheckResult
)

const (
	defaultDegradedThresholdMs = 2500
	sslExpiryWarningWindow     = 7 * 24 * time.Hour
)

type Prober struct {
	region              string
	guard               *contracts.URLGuard
	strictClient        *http.Client
	insecureClient      *http.Client
	degradedThresholdMs int
}

// NewProber creates a Prober using the ALLOW_INTERNAL_PROBES environment value for backward compatibility with unit tests.
func NewProber(region string) *Prober {
	return NewProberWithOptions(region, strings.EqualFold(os.Getenv("ALLOW_INTERNAL_PROBES"), "true"), defaultDegradedThresholdMs)
}

// NewProberWithOptions creates a Prober with explicit SSRF internal-probe and degraded-latency settings.
func NewProberWithOptions(region string, allowInternal bool, degradedThresholdMs int) *Prober {
	if degradedThresholdMs < 100 {
		degradedThresholdMs = defaultDegradedThresholdMs
	}
	guard := ssrf.NewGuard(allowInternal)

	makeClient := func(insecureSkipVerify bool) *http.Client {
		transport := &http.Transport{
			DialContext:           guard.SafeDialContext(10 * time.Second),
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          100,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
			TLSClientConfig: &tls.Config{
				MinVersion:         tls.VersionTLS12,
				InsecureSkipVerify: insecureSkipVerify, //nolint:gosec // Explicitly requested per-monitor when ssl_check_enabled=false
			},
		}
		return &http.Client{
			Transport:     transport,
			CheckRedirect: guard.SafeCheckRedirect,
		}
	}

	return &Prober{
		region:              region,
		guard:               guard,
		strictClient:        makeClient(false),
		insecureClient:      makeClient(true),
		degradedThresholdMs: degradedThresholdMs,
	}
}

// Execute performs an HTTP/HTTPS probe with bounded timeout, SSRF protection, SSL verification control, and safe latency telemetry.
func (p *Prober) Execute(ctx context.Context, job CheckJob) CheckResult {
	checkedAt := time.Now().UTC()
	result := CheckResult{
		JobID:     job.JobID,
		MonitorID: job.MonitorID,
		UserID:    job.UserID,
		Region:    p.region,
		CheckedAt: checkedAt,
	}

	parsedURL, err := p.guard.ValidateTargetURL(job.URL)
	if err != nil {
		result.Status = "DOWN"
		result.ErrorMessage = fmt.Sprintf("SSRF blocked or invalid URL: %v", err)
		return result
	}

	timeout := time.Duration(job.TimeoutSeconds) * time.Second
	if timeout <= 0 || timeout > 60*time.Second {
		timeout = 10 * time.Second
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Accumulate per-hop durations safely across redirects so failed hops can never produce negative latencies.
	var (
		traceMu   sync.Mutex
		dnsStart  time.Time
		connStart time.Time
		tlsStart  time.Time
		dnsDur    time.Duration
		connDur   time.Duration
		tlsDur    time.Duration
	)

	trace := &httptrace.ClientTrace{
		DNSStart: func(_ httptrace.DNSStartInfo) {
			traceMu.Lock()
			dnsStart = time.Now()
			traceMu.Unlock()
		},
		DNSDone: func(_ httptrace.DNSDoneInfo) {
			traceMu.Lock()
			if !dnsStart.IsZero() {
				if d := time.Since(dnsStart); d > 0 {
					dnsDur += d
				}
				dnsStart = time.Time{}
			}
			traceMu.Unlock()
		},
		ConnectStart: func(_, _ string) {
			traceMu.Lock()
			connStart = time.Now()
			traceMu.Unlock()
		},
		ConnectDone: func(_, _ string, _ error) {
			traceMu.Lock()
			if !connStart.IsZero() {
				if d := time.Since(connStart); d > 0 {
					connDur += d
				}
				connStart = time.Time{}
			}
			traceMu.Unlock()
		},
		TLSHandshakeStart: func() {
			traceMu.Lock()
			tlsStart = time.Now()
			traceMu.Unlock()
		},
		TLSHandshakeDone: func(_ tls.ConnectionState, _ error) {
			traceMu.Lock()
			if !tlsStart.IsZero() {
				if d := time.Since(tlsStart); d > 0 {
					tlsDur += d
				}
				tlsStart = time.Time{}
			}
			traceMu.Unlock()
		},
	}

	var reqBody io.Reader
	if job.Body != "" {
		reqBody = bytes.NewBufferString(job.Body)
	}

	method := strings.ToUpper(job.Method)
	if method == "" {
		method = http.MethodGet
	}

	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(reqCtx, trace), method, parsedURL.String(), reqBody)
	if err != nil {
		result.Status = "DOWN"
		result.ErrorMessage = fmt.Sprintf("failed to build request: %v", err)
		return result
	}

	req.Header.Set("User-Agent", "PulseWatch-ProbeWorker/1.0 (+https://pulsewatch.dev)")
	for k, v := range job.Headers {
		req.Header.Set(k, v)
	}

	client := p.strictClient
	if !job.SSLCheckEnabled {
		client = p.insecureClient
	}

	start := time.Now()
	resp, err := client.Do(req)
	totalDuration := time.Since(start)

	traceMu.Lock()
	result.ResponseTimeMs = int(totalDuration.Milliseconds())
	result.DNSLookupMs = int(dnsDur.Milliseconds())
	result.TCPConnectMs = int(connDur.Milliseconds())
	result.TLSHandshakeMs = int(tlsDur.Milliseconds())
	traceMu.Unlock()

	if err != nil {
		result.Status = "DOWN"
		result.ErrorMessage = sanitizeError(err)
		return result
	}
	defer resp.Body.Close()

	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
	result.StatusCode = resp.StatusCode

	expectedStatus := job.ExpectedStatusCode
	if expectedStatus == 0 {
		expectedStatus = http.StatusOK
	}

	isExpected := (result.StatusCode == expectedStatus) ||
		(job.ExpectedStatusCode == 0 && result.StatusCode >= 200 && result.StatusCode < 300)

	if !isExpected {
		result.Status = "DOWN"
		result.ErrorMessage = fmt.Sprintf("HTTP status %d does not match expected %d", result.StatusCode, expectedStatus)
		return result
	}

	if job.SSLCheckEnabled && resp.TLS != nil && len(resp.TLS.PeerCertificates) > 0 {
		leaf := resp.TLS.PeerCertificates[0]
		if time.Until(leaf.NotAfter) < sslExpiryWarningWindow {
			result.Status = "DEGRADED"
			result.ErrorMessage = fmt.Sprintf("TLS certificate expires soon (%s)", leaf.NotAfter.UTC().Format(time.RFC3339))
			return result
		}
	}

	if result.ResponseTimeMs > p.degradedThresholdMs {
		result.Status = "DEGRADED"
		result.ErrorMessage = fmt.Sprintf("High response latency: %dms", result.ResponseTimeMs)
		return result
	}

	result.Status = "UP"
	return result
}

func sanitizeError(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if strings.Contains(msg, "context deadline exceeded") {
		return "Request timed out"
	}
	if strings.Contains(msg, "connection refused") {
		return "Connection refused"
	}
	if strings.Contains(msg, "no such host") {
		return "DNS resolution failed: host not found"
	}
	if strings.Contains(msg, "certificate") || strings.Contains(msg, "x509:") {
		return "TLS/SSL certificate validation failed"
	}
	return msg
}
