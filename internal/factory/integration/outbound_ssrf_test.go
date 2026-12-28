package integration

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

// LV-SEC-3: Default OutboundHTTP client must never follow redirects and must
// block SSRF targets (loopback, RFC1918, link-local/metadata, CGNAT, IPv6 ULA).
func TestOutboundHTTP_DefaultClientBlocksRedirectsAndSSRF(t *testing.T) {
	c := getDefaultOutboundClient()
	if c.CheckRedirect == nil {
		t.Fatal("expected CheckRedirect to be configured on default OutboundHTTP client")
	}
	if err := c.CheckRedirect(nil, nil); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("CheckRedirect = %v, want http.ErrUseLastResponse", err)
	}

	for _, raw := range []string{
		"127.0.0.1", "10.0.0.1", "172.16.0.1", "192.168.1.1",
		"169.254.169.254", "100.64.0.1", "0.0.0.0", "224.0.0.1",
		"::1", "fc00::1", "fd00::1",
	} {
		if !isBlockedOutboundIP(net.ParseIP(raw)) {
			t.Fatalf("isBlockedOutboundIP(%s) = false, want true", raw)
		}
	}
	if isBlockedOutboundIP(net.ParseIP("93.184.216.34")) {
		t.Fatal("public IP 93.184.216.34 must not be blocked")
	}

	out := &OutboundHTTP{}
	for _, target := range []string{
		"http://127.0.0.1:8080/secret",
		"https://169.254.169.254/latest/meta-data/",
		"https://100.64.0.5/internal",
		"https://localhost/hook",
	} {
		_, err := out.Do(context.Background(), http.MethodPost, target, "tok_secret", map[string]string{"a": "b"}, "wi_1", "chain", nil)
		if !errors.Is(err, ErrOutboundSSRFBlocked) {
			t.Fatalf("OutboundHTTP.Do(%q) err = %v, want ErrOutboundSSRFBlocked", target, err)
		}
	}

	// Explicit loopback BaseURL (used by E2E harness) allows ONLY its exact host:port
	// while still refusing redirects and all other SSRF targets.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redir" {
			http.Redirect(w, r, "https://evil.example/steal", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	loopOut := &OutboundHTTP{BaseURL: srv.URL}
	resp, err := loopOut.Do(context.Background(), http.MethodPost, srv.URL+"/ok", "tok", map[string]string{"a": "b"}, "wi_1", "chain", nil)
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("explicit loopback BaseURL /ok = (%v, %v), want 201", resp, err)
	}
	_ = resp.Body.Close()

	resp, err = loopOut.Do(context.Background(), http.MethodPost, srv.URL+"/redir", "tok", map[string]string{"a": "b"}, "wi_1", "chain", nil)
	if err != nil || resp.StatusCode != http.StatusFound {
		t.Fatalf("explicit loopback BaseURL /redir must not follow redirect: (%v, %v), want 302", resp, err)
	}
	_ = resp.Body.Close()

	if _, err := loopOut.Do(context.Background(), http.MethodPost, "https://169.254.169.254/latest/meta-data/", "tok", nil, "wi_1", "chain", nil); !errors.Is(err, ErrOutboundSSRFBlocked) {
		t.Fatalf("explicit loopback BaseURL must still block metadata IP, got %v", err)
	}
}
