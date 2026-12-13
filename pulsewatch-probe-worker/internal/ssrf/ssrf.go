package ssrf

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"os"
	"time"

	contracts "pulsewatch-contracts"
)

var (
	ErrInvalidScheme = contracts.ErrInvalidScheme
	ErrEmbeddedUser  = contracts.ErrEmbeddedUser
	ErrSSRFBlocked   = contracts.ErrSSRFBlocked
	ErrEmptyHost     = contracts.ErrEmptyHost
	ErrTooManyHops   = contracts.ErrTooManyHops
)

// NewGuard creates a URLGuard using an explicit allowInternal boolean instead of reading global environment state.
func NewGuard(allowInternal bool) *contracts.URLGuard {
	return contracts.NewURLGuard(allowInternal, 10)
}

func defaultGuard() *contracts.URLGuard {
	return contracts.NewURLGuard(os.Getenv("ALLOW_INTERNAL_PROBES") == "true", 10)
}

// IsPrivateOrBlockedIP reports whether ip belongs to a prohibited private, loopback, or reserved range.
func IsPrivateOrBlockedIP(ip net.IP) bool {
	return defaultGuard().IsBlockedIP(ip)
}

// ValidateTargetURL validates rawURL against SSRF vectors using the default guard.
func ValidateTargetURL(rawURL string) (*url.URL, error) {
	return defaultGuard().ValidateTargetURL(rawURL)
}

// SafeDialContext returns a DialContext function enforcing SSRF checks at the TCP socket level.
func SafeDialContext() func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return defaultGuard().SafeDialContext(10*time.Second)(ctx, network, addr)
	}
}

// SafeCheckRedirect validates redirect hops against SSRF rules.
func SafeCheckRedirect(req *http.Request, via []*http.Request) error {
	return defaultGuard().SafeCheckRedirect(req, via)
}
