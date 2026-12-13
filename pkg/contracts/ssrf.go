package contracts

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"
)

var (
	ErrInvalidScheme = errors.New("only http and https schemes are permitted")
	ErrEmbeddedUser  = errors.New("embedded user credentials in URL are prohibited")
	ErrSSRFBlocked   = errors.New("destination IP address belongs to a prohibited private, loopback, or internal range")
	ErrEmptyHost     = errors.New("target host cannot be empty")
	ErrTooManyHops   = errors.New("maximum redirect limit exceeded")
)

var (
	ipv4ProhibitedCIDRs []*net.IPNet
	ipv6ProhibitedCIDRs []*net.IPNet
	nat64WellKnown      *net.IPNet
	nat64Local          *net.IPNet
	sixToFourPrefix     *net.IPNet
	teredoPrefix        *net.IPNet
	v4CompatPrefix      *net.IPNet
)

func init() {
	rawV4 := []string{
		"0.0.0.0/8",          // Current network
		"10.0.0.0/8",         // Private RFC 1918
		"100.64.0.0/10",      // Shared address space RFC 6598
		"127.0.0.0/8",        // Loopback
		"169.254.0.0/16",     // Link-local & cloud instance metadata
		"172.16.0.0/12",      // Private RFC 1918
		"192.0.0.0/24",       // IETF protocol assignments
		"192.0.2.0/24",       // Documentation TEST-NET-1
		"192.88.99.0/24",     // 6to4 relay anycast
		"192.168.0.0/16",     // Private RFC 1918
		"198.18.0.0/15",      // Benchmarking
		"198.51.100.0/24",    // Documentation TEST-NET-2
		"203.0.113.0/24",     // Documentation TEST-NET-3
		"224.0.0.0/4",        // Multicast
		"240.0.0.0/4",        // Reserved
		"255.255.255.255/32", // Limited broadcast
	}
	for _, cidr := range rawV4 {
		if _, ipNet, err := net.ParseCIDR(cidr); err == nil {
			ipv4ProhibitedCIDRs = append(ipv4ProhibitedCIDRs, ipNet)
		}
	}

	rawV6 := []string{
		"::/128",         // Unspecified
		"::1/128",        // Loopback
		"::/96",          // Deprecated IPv4-compatible IPv6
		"64:ff9b::/96",   // NAT64 well-known prefix (RFC 6052)
		"64:ff9b:1::/48", // NAT64 local-use prefix (RFC 8215)
		"100::/64",       // Discard prefix
		"2001:db8::/32",  // Documentation
		"fc00::/7",       // Unique local address (ULA)
		"fe80::/10",      // Link-local unicast
		"ff00::/8",       // Multicast
	}
	for _, cidr := range rawV6 {
		if _, ipNet, err := net.ParseCIDR(cidr); err == nil {
			ipv6ProhibitedCIDRs = append(ipv6ProhibitedCIDRs, ipNet)
		}
	}

	_, nat64WellKnown, _ = net.ParseCIDR("64:ff9b::/96")
	_, nat64Local, _ = net.ParseCIDR("64:ff9b:1::/48")
	_, sixToFourPrefix, _ = net.ParseCIDR("2002::/16")
	_, teredoPrefix, _ = net.ParseCIDR("2001::/32")
	_, v4CompatPrefix, _ = net.ParseCIDR("::/96")
}

// URLGuard validates URLs and outbound TCP connections against SSRF attacks.
type URLGuard struct {
	AllowInternal bool
	MaxRedirects  int
}

// NewURLGuard returns a URLGuard configured with explicit internal-probe policy.
func NewURLGuard(allowInternal bool, maxRedirects int) *URLGuard {
	if maxRedirects <= 0 {
		maxRedirects = 10
	}
	return &URLGuard{
		AllowInternal: allowInternal,
		MaxRedirects:  maxRedirects,
	}
}

// IsBlockedIP reports whether ip belongs to a private, loopback, metadata, or special-use range.
func (g *URLGuard) IsBlockedIP(ip net.IP) bool {
	if g != nil && g.AllowInternal {
		return false
	}
	return IsPrivateOrReservedIP(ip)
}

// IsPrivateOrReservedIP reports whether ip is private, loopback, metadata, NAT64/6to4-encapsulated private, or reserved.
func IsPrivateOrReservedIP(ip net.IP) bool {
	if len(ip) == 0 {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}

	if ip4 := ip.To4(); ip4 != nil {
		for _, block := range ipv4ProhibitedCIDRs {
			if block.Contains(ip4) {
				return true
			}
		}
		return false
	}

	ip16 := ip.To16()
	if ip16 == nil {
		return true
	}

	for _, block := range ipv6ProhibitedCIDRs {
		if block.Contains(ip16) {
			return true
		}
	}

	// Inspect embedded IPv4 in 6to4 (2002::/16 -> bytes 2..6)
	if sixToFourPrefix != nil && sixToFourPrefix.Contains(ip16) {
		embedded := net.IP(ip16[2:6])
		if IsPrivateOrReservedIP(embedded) {
			return true
		}
	}

	// Inspect embedded IPv4 in Teredo (2001::/32 -> XORed last 4 bytes)
	if teredoPrefix != nil && teredoPrefix.Contains(ip16) {
		raw := binary.BigEndian.Uint32(ip16[12:16]) ^ 0xffffffff
		embedded := make(net.IP, 4)
		binary.BigEndian.PutUint32(embedded, raw)
		if IsPrivateOrReservedIP(embedded) {
			return true
		}
	}

	// Inspect embedded IPv4 in NAT64 / v4-compatible (last 4 bytes)
	if (nat64WellKnown != nil && nat64WellKnown.Contains(ip16)) ||
		(nat64Local != nil && nat64Local.Contains(ip16)) ||
		(v4CompatPrefix != nil && v4CompatPrefix.Contains(ip16)) {
		return true
	}

	return false
}

// ValidateTargetURL validates scheme, credentials, host, and literal IP ranges.
func (g *URLGuard) ValidateTargetURL(rawURL string) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, ErrEmptyHost
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("malformed URL: %w", err)
	}

	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, ErrInvalidScheme
	}

	if parsed.User != nil {
		return nil, ErrEmbeddedUser
	}

	hostname := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if hostname == "" {
		return nil, ErrEmptyHost
	}

	if !(g != nil && g.AllowInternal) {
		if hostname == "localhost" || strings.HasSuffix(hostname, ".localhost") || strings.HasSuffix(hostname, ".internal") {
			return nil, ErrSSRFBlocked
		}
	}

	if ip := net.ParseIP(hostname); ip != nil {
		if g.IsBlockedIP(ip) {
			return nil, ErrSSRFBlocked
		}
	}

	return parsed, nil
}

// SafeDialContext resolves DNS and pins the connection to a verified public IP to prevent DNS rebinding.
func (g *URLGuard) SafeDialContext(dialTimeout time.Duration) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if dialTimeout <= 0 {
		dialTimeout = 10 * time.Second
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}

		ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
		if err != nil {
			return nil, fmt.Errorf("dns resolution failed: %w", err)
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("no IP addresses resolved for host %s", host)
		}

		var targetIP net.IP
		for _, ip := range ips {
			if g.IsBlockedIP(ip) {
				return nil, fmt.Errorf("%w: %s resolved to %s", ErrSSRFBlocked, host, ip.String())
			}
			if targetIP == nil {
				targetIP = ip
			}
		}

		dialer := &net.Dialer{
			Timeout:   dialTimeout,
			KeepAlive: 30 * time.Second,
			Control: func(_, address string, _ syscall.RawConn) error {
				h, _, splitErr := net.SplitHostPort(address)
				if splitErr == nil {
					if parsedIP := net.ParseIP(h); parsedIP != nil && g.IsBlockedIP(parsedIP) {
						return fmt.Errorf("%w: attempted connection to %s", ErrSSRFBlocked, parsedIP.String())
					}
				}
				return nil
			},
		}

		targetAddr := net.JoinHostPort(targetIP.String(), port)
		return dialer.DialContext(ctx, network, targetAddr)
	}
}

// SafeCheckRedirect enforces hop limits and SSRF checks across HTTP redirects.
func (g *URLGuard) SafeCheckRedirect(req *http.Request, via []*http.Request) error {
	maxHops := 10
	if g != nil && g.MaxRedirects > 0 {
		maxHops = g.MaxRedirects
	}
	if len(via) >= maxHops {
		return ErrTooManyHops
	}
	if _, err := g.ValidateTargetURL(req.URL.String()); err != nil {
		return fmt.Errorf("redirect target blocked by SSRF protection: %w", err)
	}
	return nil
}
