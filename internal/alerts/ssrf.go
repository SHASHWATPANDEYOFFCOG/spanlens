package alerts

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// Server-side request forgery (SSRF): webhook URLs are user input that the
// server fetches, so without checks a rule could point at the cloud
// metadata service (169.254.169.254), the database or anything else only
// reachable from inside the network. Two layers stop that:
//
//  1. CheckWebhookURL rejects bad schemes and literal internal addresses
//     when the rule is saved, so the user gets an immediate error.
//  2. The HTTP client's dialer checks the IP actually being connected to.
//     This is the real control: a hostname can resolve to an internal
//     address, or be re-pointed there after the rule was saved (DNS
//     rebinding), and only the dial-time check sees the final address.

// ErrBlockedAddress means a webhook resolved to an address that is not
// publicly routable.
var ErrBlockedAddress = errors.New("webhook address is not publicly routable")

// blockedPrefixes covers special-purpose ranges netip's predicates miss.
var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // "this network"
	netip.MustParsePrefix("100.64.0.0/10"),   // carrier-grade NAT
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // documentation
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking
	netip.MustParsePrefix("198.51.100.0/24"), // documentation
	netip.MustParsePrefix("203.0.113.0/24"),  // documentation
	netip.MustParsePrefix("240.0.0.0/4"),     // reserved, includes broadcast
	netip.MustParsePrefix("64:ff9b::/96"),    // NAT64: can reach internal IPv4
	netip.MustParsePrefix("64:ff9b:1::/48"),  // local-use NAT64
	netip.MustParsePrefix("2001:db8::/32"),   // documentation
	netip.MustParsePrefix("2002::/16"),       // 6to4: embeds an IPv4 address
}

// Blocked reports whether addr must not be contacted.
func Blocked(addr netip.Addr) bool {
	addr = addr.Unmap() // ::ffff:10.0.0.1 is 10.0.0.1
	if !addr.IsValid() || addr.IsLoopback() || addr.IsPrivate() || addr.IsUnspecified() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsInterfaceLocalMulticast() || addr.IsMulticast() {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// CheckWebhookURL validates a webhook URL when a rule is saved. With
// allowPrivate (local development only) http and internal addresses are
// accepted, so a receiver on localhost can be used.
func CheckWebhookURL(raw string, allowPrivate bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return errors.New("must be an absolute URL")
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && allowPrivate:
	default:
		return errors.New("must use https")
	}
	if u.User != nil {
		return errors.New("must not contain credentials; the request is signed instead")
	}
	if u.Fragment != "" {
		return errors.New("must not contain a fragment")
	}
	host := u.Hostname()
	if allowPrivate {
		return nil
	}
	lower := strings.ToLower(strings.TrimSuffix(host, "."))
	if lower == "localhost" || strings.HasSuffix(lower, ".localhost") || strings.HasSuffix(lower, ".internal") || strings.HasSuffix(lower, ".local") {
		return errors.New("must be a public host")
	}
	if a, err := netip.ParseAddr(host); err == nil && Blocked(a) {
		return errors.New("must be a public address")
	}
	return nil
}

// NewHTTPClient returns the client webhooks are sent with: dial-time
// address checks, no redirects (a 3xx is a failed delivery), no proxy from
// the environment (a proxy would make the dial check see the proxy's
// address instead of the target's) and a total timeout.
func NewHTTPClient(timeout time.Duration, allowPrivate bool) *http.Client {
	dialer := &net.Dialer{
		Timeout: 5 * time.Second,
		Control: func(network, address string, _ syscall.RawConn) error {
			if allowPrivate {
				return nil
			}
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return fmt.Errorf("%w: %s", ErrBlockedAddress, address)
			}
			if Blocked(ap.Addr()) {
				return fmt.Errorf("%w: %s", ErrBlockedAddress, ap.Addr())
			}
			return nil
		},
	}
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           func(ctx context.Context, n, a string) (net.Conn, error) { return dialer.DialContext(ctx, n, a) },
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: timeout,
		MaxIdleConns:          20,
		IdleConnTimeout:       30 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}
