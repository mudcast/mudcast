package attest

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"syscall"
	"time"
)

// ErrNonPublicAddress reports an outbound connection to a non-public address.
var ErrNonPublicAddress = errors.New("attest: non-public destination forbidden")

// Special-purpose ranges that netip's predicates do not cover.
var nonPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

var globalUnicast6 = netip.MustParsePrefix("2000::/3")

// IsPublicAddr reports whether ip is a publicly routable unicast address.
// IPv6 translation ranges (NAT64 and similar) are rejected.
func IsPublicAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.Zone() != "" || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	if ip.Is6() && !globalUnicast6.Contains(ip) {
		return false
	}
	for _, p := range nonPublicPrefixes {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// PublicDialControl is a net.Dialer.Control hook. It runs on the resolved
// address of every connection attempt, so DNS rebinding and redirects cannot
// reach non-public destinations.
func PublicDialControl(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || !IsPublicAddr(ap.Addr()) {
		return ErrNonPublicAddress
	}
	return nil
}

// publicTransport ignores environment proxies, which would bypass the dial check.
var publicTransport = &http.Transport{
	DialContext:         (&net.Dialer{Timeout: 5 * time.Second, Control: PublicDialControl}).DialContext,
	ForceAttemptHTTP2:   true,
	TLSHandshakeTimeout: 5 * time.Second,
	MaxIdleConns:        32,
	IdleConnTimeout:     30 * time.Second,
}

// CanonicalDomain normalizes a MUD's DNS name for fetching and ownership
// comparison: lowercase ASCII (punycode for IDNs), no trailing dot and no
// default :443. IP literals, other ports and URL syntax are rejected.
func CanonicalDomain(domain string) (string, error) {
	d := strings.ToLower(strings.TrimSpace(domain))
	d = strings.TrimSuffix(strings.TrimSuffix(d, ":443"), ".")
	invalid := fmt.Errorf("%w: %q", ErrInvalidDomain, domain)
	if d == "" || len(d) > 253 {
		return "", invalid
	}
	labels := strings.Split(d, ".")
	if len(labels) < 2 {
		return "", invalid
	}
	for _, l := range labels {
		if l == "" || len(l) > 63 || strings.Trim(l, "abcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
			return "", invalid
		}
	}
	// A numeric final label is an IP address in one of its spellings.
	last := labels[len(labels)-1]
	if strings.Trim(last, "0123456789") == "" || strings.HasPrefix(last, "0x") {
		return "", invalid
	}
	return d, nil
}
