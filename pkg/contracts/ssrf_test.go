package contracts

import (
	"net"
	"net/http"
	"net/url"
	"testing"
)

func TestURLGuard_IsBlockedIP(t *testing.T) {
	guard := NewURLGuard(false, 5)

	tests := []struct {
		ip      string
		blocked bool
	}{
		{"127.0.0.1", true},
		{"::1", true},
		{"::ffff:127.0.0.1", true},
		{"::7f00:1", true},            // IPv4-compatible IPv6
		{"64:ff9b::10.0.0.1", true},   // NAT64 well-known
		{"64:ff9b::8.8.8.8", true},    // NAT64 translator blocked
		{"2002:7f00:0001::", true},    // 6to4 encapsulating 127.0.0.1
		{"2002:a9fe:a9fe::", true},    // 6to4 encapsulating 169.254.169.254
		{"10.0.0.1", true},
		{"172.16.0.1", true},
		{"192.168.1.1", true},
		{"169.254.169.254", true},
		{"8.8.8.8", false},
		{"1.1.1.1", false},
	}

	for _, tt := range tests {
		parsed := net.ParseIP(tt.ip)
		if parsed == nil {
			t.Fatalf("failed to parse IP %s", tt.ip)
		}
		if got := guard.IsBlockedIP(parsed); got != tt.blocked {
			t.Errorf("IP %s: expected blocked=%t, got %t", tt.ip, tt.blocked, got)
		}
	}

	permissive := NewURLGuard(true, 5)
	if permissive.IsBlockedIP(net.ParseIP("127.0.0.1")) {
		t.Error("expected 127.0.0.1 to be permitted when AllowInternal=true")
	}
}

func TestURLGuard_ValidateTargetURL(t *testing.T) {
	guard := NewURLGuard(false, 5)

	blocked := []string{
		"http://localhost:8080/health",
		"http://api.localhost/secret",
		"http://169.254.169.254/latest/meta-data/",
		"http://[64:ff9b::a9fe:a9fe]/",
		"file:///etc/passwd",
		"http://user:pass@example.com",
		"",
	}
	for _, raw := range blocked {
		if _, err := guard.ValidateTargetURL(raw); err == nil {
			t.Errorf("expected %q to be blocked, got nil", raw)
		}
	}

	if _, err := guard.ValidateTargetURL("https://example.com/health"); err != nil {
		t.Errorf("expected https://example.com/health to be valid, got %v", err)
	}

	req, _ := http.NewRequest(http.MethodGet, "http://169.254.169.254/secret", nil)
	if err := guard.SafeCheckRedirect(req, []*http.Request{{URL: &url.URL{Scheme: "https", Host: "example.com"}}}); err == nil {
		t.Error("expected redirect to metadata IP to fail")
	}
}
