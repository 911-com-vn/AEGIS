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
	netip.MustParsePrefix("240.0.0.0/4"), // reserved / broadcast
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

// IsBlockedHost reports whether host is empty or a reserved local/internal DNS name.
func IsBlockedHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	return h == "" || h == "localhost" ||
		strings.HasSuffix(h, ".localhost") ||
		strings.HasSuffix(h, ".local") ||
		strings.HasSuffix(h, ".internal")
}

// ValidatePublicHTTPURLSyntax validates scheme, userinfo, hostname, and literal
// IP ranges without performing a network DNS lookup (safe for create/save paths
// and offline validation).
func ValidatePublicHTTPURLSyntax(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return fmt.Errorf("%w: invalid http(s) url", ErrSSRFBlocked)
	}
	if u.User != nil {
		return fmt.Errorf("%w: userinfo forbidden", ErrSSRFBlocked)
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if IsBlockedHost(host) {
		return fmt.Errorf("%w: blocked host", ErrSSRFBlocked)
	}
	if ip := net.ParseIP(host); ip != nil {
		if IsBlockedIP(ip) {
			return fmt.Errorf("%w: blocked ip", ErrSSRFBlocked)
		}
	}
	return nil
}

// ValidatePublicHTTPURL checks scheme, userinfo, hostname, and resolved IPs against SSRF ranges.
func ValidatePublicHTTPURL(ctx context.Context, rawURL string) error {
	if err := ValidatePublicHTTPURLSyntax(rawURL); err != nil {
		return err
	}
	u, _ := url.Parse(strings.TrimSpace(rawURL))
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if ip := net.ParseIP(host); ip != nil {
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
	return NewSSRFSafeHTTPClientWithAllowedLoopback(timeout, nil)
}

// NewSSRFSafeHTTPClientWithAllowedLoopback behaves like NewSSRFSafeHTTPClient
// while permitting explicitly operator-configured loopback host:port endpoints
// (e.g. local test/webhook receivers). Redirects are still unconditionally
// blocked, and non-loopback private/metadata/CGNAT addresses remain denied.
func NewSSRFSafeHTTPClientWithAllowedLoopback(timeout time.Duration, allowedLoopbackHostPorts []string) *http.Client {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	allowLoopback := map[string]struct{}{}
	for _, hp := range allowedLoopbackHostPorts {
		norm := strings.ToLower(strings.TrimSpace(hp))
		if norm != "" {
			allowLoopback[norm] = struct{}{}
		}
	}
	dialer := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, ErrSSRFBlocked
			}
			normAddr := strings.ToLower(net.JoinHostPort(host, port))
			_, loopbackPermitted := allowLoopback[normAddr]
			if !loopbackPermitted && IsBlockedHost(host) {
				return nil, ErrSSRFBlocked
			}
			if ip := net.ParseIP(host); ip != nil {
				if loopbackPermitted && ip.IsLoopback() {
					return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				}
				if IsBlockedIP(ip) {
					return nil, ErrSSRFBlocked
				}
				return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil || len(ips) == 0 {
				return nil, ErrSSRFBlocked
			}
			for _, ip := range ips {
				if loopbackPermitted && ip.IP.IsLoopback() {
					continue
				}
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
