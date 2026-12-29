package redact

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// ErrSSRFBlocked is returned when an outbound URL resolves to a blocked local,
// private, CGNAT, link-local, or metadata address (DF-11 / DIFY-SEC-08).
var ErrSSRFBlocked = errors.New("ssrf_blocked_destination")

var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),  // CGNAT (Tailscale/cloud)
	netip.MustParsePrefix("127.0.0.0/8"),    // IPv4 loopback
	netip.MustParsePrefix("169.254.0.0/16"), // link-local / cloud metadata
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("::/128"),
	netip.MustParsePrefix("::1/128"),   // IPv6 loopback
	netip.MustParsePrefix("fc00::/7"),  // IPv6 ULA
	netip.MustParsePrefix("fe80::/10"), // IPv6 link-local
	netip.MustParsePrefix("ff00::/8"),
}

// IsBlockedIP reports whether ip belongs to any non-public address range.
func IsBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	for _, p := range blockedPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// ValidatePublicHTTPURL checks scheme, hostname, and resolved IPs against SSRF ranges.
func ValidatePublicHTTPURL(ctx context.Context, rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return fmt.Errorf("%w: invalid http(s) url", ErrSSRFBlocked)
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return fmt.Errorf("%w: blocked host", ErrSSRFBlocked)
	}
	if ip := net.ParseIP(host); ip != nil {
		if IsBlockedIP(ip) {
			return fmt.Errorf("%w: blocked ip", ErrSSRFBlocked)
		}
		return nil
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(ips) == 0 {
		return fmt.Errorf("%w: unresolvable host", ErrSSRFBlocked)
	}
	for _, ip := range ips {
		if IsBlockedIP(ip.IP) {
			return fmt.Errorf("%w: resolved to blocked ip", ErrSSRFBlocked)
		}
	}
	return nil
}

// NewSSRFSafeHTTPClient returns an http.Client that blocks redirects, redacts
// sensitive transport errors (DF-17), and re-checks resolved IPs at dial time
// to defeat DNS rebinding (DF-11).
func NewSSRFSafeHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	dialer := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, ErrSSRFBlocked
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil || len(ips) == 0 {
				return nil, ErrSSRFBlocked
			}
			for _, ip := range ips {
				if IsBlockedIP(ip.IP) {
					return nil, ErrSSRFBlocked
				}
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
		},
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: SafeTransport(tr),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}
