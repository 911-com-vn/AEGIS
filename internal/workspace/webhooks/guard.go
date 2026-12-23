package webhooks

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// Guard blocks non-HTTPS, private, loopback, link-local and metadata targets.
// It is applied both at registration and at delivery time (SSRF defense in
// depth), including DNS resolution to catch rebinding to internal IPs.
type Guard struct {
	// Resolve defaults to net.DefaultResolver.LookupIPAddr; injectable in tests.
	Resolve func(ctx context.Context, host string) ([]net.IP, error)
}

func (g *Guard) resolve(ctx context.Context, host string) ([]net.IP, error) {
	if g != nil && g.Resolve != nil {
		return g.Resolve(ctx, host)
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	ips := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		ips = append(ips, a.IP)
	}
	return ips, nil
}

// ValidateTarget returns ErrSSRFBlocked for any unsafe target.
func (g *Guard) ValidateTarget(ctx context.Context, raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%w: invalid url", ErrSSRFBlocked)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return fmt.Errorf("%w: non-https scheme", ErrSSRFBlocked)
	}
	if u.User != nil || u.Host == "" {
		return fmt.Errorf("%w: userinfo or empty host", ErrSSRFBlocked)
	}
	host := u.Hostname()
	if host == "" || strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") ||
		strings.EqualFold(host, "localhost") {
		return fmt.Errorf("%w: internal hostname", ErrSSRFBlocked)
	}
	if ip := net.ParseIP(host); ip != nil {
		if blockedIP(ip) {
			return fmt.Errorf("%w: blocked ip %s", ErrSSRFBlocked, ip.String())
		}
		return nil
	}
	ips, err := g.resolve(ctx, host)
	if err != nil || len(ips) == 0 {
		return fmt.Errorf("%w: dns resolution failed", ErrSSRFBlocked)
	}
	for _, ip := range ips {
		if blockedIP(ip) {
			return fmt.Errorf("%w: resolves to blocked ip %s", ErrSSRFBlocked, ip.String())
		}
	}
	return nil
}

func blockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	v4 := ip.To4()
	if v4 != nil {
		if v4[0] == 10 || v4[0] == 127 || v4[0] == 0 || v4[0] >= 224 {
			return true
		}
		if v4[0] == 169 && v4[1] == 254 { // link-local / cloud metadata 169.254.169.254
			return true
		}
		if v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31 { // 172.16.0.0/12
			return true
		}
		if v4[0] == 192 && v4[1] == 168 { // 192.168.0.0/16
			return true
		}
		if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 { // CGNAT 100.64.0.0/10
			return true
		}
		return false
	}
	// IPv6 loopback, link-local, unique-local, unspecified, multicast.
	return ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsPrivate() || ip.IsUnspecified() || ip.IsMulticast() ||
		(strings.HasPrefix(strings.ToLower(ip.String()), "fc") || strings.HasPrefix(strings.ToLower(ip.String()), "fd"))
}

// DialContext validates the resolved IP before opening a connection so DNS
// rebinding between validation and dial cannot reach an internal address.
func (g *Guard) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if ip := net.ParseIP(host); ip != nil {
		if blockedIP(ip) {
			return nil, fmt.Errorf("%w: blocked ip %s", ErrSSRFBlocked, ip.String())
		}
		return (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
	}
	ips, err := g.resolve(ctx, host)
	if err != nil || len(ips) == 0 {
		return nil, fmt.Errorf("%w: dns resolution failed", ErrSSRFBlocked)
	}
	for _, ip := range ips {
		if blockedIP(ip) {
			return nil, fmt.Errorf("%w: resolves to blocked ip %s", ErrSSRFBlocked, ip.String())
		}
	}
	return (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(ips[0].String(), port))
}

// SafeTransport returns an http.Transport with SSRF-guarded dialing.
func (g *Guard) SafeTransport() *http.Transport {
	return &http.Transport{DialContext: g.DialContext}
}
