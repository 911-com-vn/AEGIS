// tests/integration/f21_webhooks_preview_test.go — §5.4 outbound webhooks
// (HMAC, 5x exponential retry, SSRF, redact) and §5.3 preview proxy scope.
package integration

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/workspace/preview"
	"github.com/aegis/aegis/internal/workspace/webhooks"
)

type f21RetryCapture struct {
	mu      sync.Mutex
	headers []http.Header
	bodies  []string
	failN   int
}

func (c *f21RetryCapture) handler(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	c.mu.Lock()
	c.headers = append(c.headers, r.Header.Clone())
	c.bodies = append(c.bodies, string(b))
	fail := len(c.headers) <= c.failN
	c.mu.Unlock()
	if fail {
		w.WriteHeader(503)
		return
	}
	w.WriteHeader(200)
}

func (c *f21RetryCapture) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.headers)
}

func TestF21OutboundWebhookHMACRetryAndSSRF(t *testing.T) {
	ctx := context.Background()
	p := auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{"ws_f21_wh"}}
	const signingSecret = "whsec_f21WebhookSecret1234"
	cap := &f21RetryCapture{failN: 2}
	srv := httptest.NewTLSServer(http.HandlerFunc(cap.handler))
	defer srv.Close()

	guard := &webhooks.Guard{Resolve: func(_ context.Context, _ string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("93.184.216.34")}, nil
	}}
	var slept []time.Duration
	svc := &webhooks.Service{
		Store: webhooks.NewMemoryStore(), Guard: guard,
		Secrets: f21StaticSecret(signingSecret),
		Doer:    f21RedirectDoer{target: srv.URL, client: srv.Client()},
		BaseBackoff: 10 * time.Millisecond,
		Sleep: func(_ context.Context, d time.Duration) error {
			slept = append(slept, d)
			return nil
		},
	}
	for _, bad := range []string{
		"http://hooks.f21.example/aegis",
		"https://127.0.0.1/hook",
		"https://169.254.169.254/latest/meta-data",
		"https://10.0.0.0/8",
	} {
		if _, err := svc.Register(ctx, p, webhooks.RegisterInput{
			WorkspaceID: "ws_f21_wh", TargetURL: bad,
			EventTypes: []string{"db.record.update"},
			SecretRef: "env:AEGIS_F21_WH", CreatedBy: p.ID,
		}); !errors.Is(err, webhooks.ErrSSRFBlocked) {
			t.Fatalf("SSRF target %q must be blocked: %v", bad, err)
		}
	}
	dto, err := svc.Register(ctx, p, webhooks.RegisterInput{
		WorkspaceID: "ws_f21_wh", TargetURL: "https://hooks.f21.example/aegis",
		EventTypes: []string{"db.record.update"},
		SecretRef: "env:AEGIS_F21_WH", CreatedBy: p.ID,
	})
	if err != nil || !dto.HasSecret {
		t.Fatalf("register: %+v err=%v", dto, err)
	}
	res := svc.Deliver(ctx, webhooks.Event{
		WorkspaceID: "ws_f21_wh", Type: "db.record.update", DeliveryID: "dlv_f21_wh_1",
		Payload: map[string]any{"contact": "alice@example.com", "token": "ghp_abcdefghijklmnop123456"},
	})
	if len(res) != 1 || !res[0].OK || res[0].Attempts != 3 {
		t.Fatalf("retry result: %+v", res)
	}
	if len(slept) != 2 || slept[0] != 10*time.Millisecond || slept[1] != 20*time.Millisecond {
		t.Fatalf("exponential backoff wrong: %+v", slept)
	}
	cap.mu.Lock()
	firstBody := cap.bodies[0]
	firstHeader := cap.headers[0]
	cap.mu.Unlock()
	if strings.Contains(firstBody, "alice@example.com") || strings.Contains(firstBody, "ghp_abcdefghijklmnop123456") {
		t.Fatalf("PII/secret not redacted: %s", firstBody)
	}
	v, err := integration.NewVerifier(integration.SchemeAegisV1, []byte(signingSecret))
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Verify(firstHeader, []byte(firstBody), nil); err != nil {
		t.Fatalf("X-AEGIS-Signature invalid: %v", err)
	}

	// Persistent failure -> exactly 5 attempts with exponential backoff.
	cap.mu.Lock()
	cap.failN = 10
	cap.mu.Unlock()
	slept = nil
	res = svc.Deliver(ctx, webhooks.Event{WorkspaceID: "ws_f21_wh", Type: "db.record.update"})
	if len(res) != 1 || res[0].OK || res[0].Attempts != webhooks.MaxAttempts {
		t.Fatalf("expected %d attempts: %+v", webhooks.MaxAttempts, res)
	}
	if len(slept) != 4 || slept[3] != 80*time.Millisecond {
		t.Fatalf("backoff sequence wrong: %+v", slept)
	}
}

type f21PreviewDoer struct{ lastURL, body string }

func (d *f21PreviewDoer) Do(req *http.Request) (*http.Response, error) {
	d.lastURL = req.URL.String()
	return &http.Response{
		StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/html"}},
		Body: io.NopCloser(strings.NewReader(d.body)), Request: req,
	}, nil
}

func TestF21PreviewProxyScopeAndRegisteredUpstream(t *testing.T) {
	ctx := context.Background()
	st := preview.NewMemoryStore()
	doer := &f21PreviewDoer{body: "<html>ok</html>"}
	svc := preview.NewService(preview.Config{Store: st, Doer: doer})
	if err := st.RegisterUpstream(ctx, preview.Upstream{
		ID: "up_f21", WorkspaceID: "ws_f21_prev", Kind: "sandbox", BaseURL: "https://sandbox.f21.internal/app",
	}); err != nil {
		t.Fatal(err)
	}
	creator := auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{"ws_f21_prev"}}
	teammate := auth.Principal{ID: "usr_bob", Kind: auth.KindHuman, Workspaces: []string{"ws_f21_prev"}}
	outsider := auth.Principal{ID: "usr_carol", Kind: auth.KindHuman, Workspaces: []string{"ws_other"}}
	admin := auth.Principal{ID: "usr_admin", Kind: auth.KindHuman, Workspaces: []string{"ws_f21_prev"}, Flags: []string{"agent.admin.console"}}

	// Unregistered upstream cannot be used.
	if _, err := svc.RegisterTarget(ctx, creator, preview.RegisterInput{
		ArtifactID: "art_x", WorkspaceID: "ws_f21_prev", CreatorID: creator.ID,
		UpstreamID: "up_arbitrary", Scope: preview.ScopePrivate,
	}); err != preview.ErrUpstreamNotRegistered {
		t.Fatalf("arbitrary upstream must be rejected: %v", err)
	}
	if _, err := svc.RegisterTarget(ctx, creator, preview.RegisterInput{
		ArtifactID: "art_1", WorkspaceID: "ws_f21_prev", CreatorID: creator.ID,
		UpstreamID: "up_f21", Scope: preview.ScopePrivate,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Proxy(ctx, "art_1", "/index.html", teammate); err != preview.ErrForbidden {
		t.Fatalf("private must deny teammate: %v", err)
	}
	resp, err := svc.Proxy(ctx, "art_1", "/index.html", creator)
	if err != nil || resp.StatusCode != 200 || doer.lastURL != "https://sandbox.f21.internal/app/index.html" ||
		resp.Header.Get("X-Content-Type-Options") != "nosniff" || resp.Header.Get("Cache-Control") != "private, no-store" {
		t.Fatalf("proxy: resp=%+v url=%s err=%v", resp, doer.lastURL, err)
	}
	if _, err := svc.Proxy(ctx, "art_1", "https://evil.example/steal", creator); err != preview.ErrInvalidInput {
		t.Fatalf("arbitrary URL proxy must be blocked: %v", err)
	}
	if _, err := svc.SetScope(ctx, creator, "art_1", preview.ScopeTeam); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authorize(ctx, "art_1", outsider); err != preview.ErrForbidden {
		t.Fatalf("team must deny outsider: %v", err)
	}
	if _, err := svc.Authorize(ctx, "art_1", teammate); err != nil {
		t.Fatalf("team must allow teammate: %v", err)
	}
	if _, err := svc.SetScope(ctx, creator, "art_1", preview.ScopePublic); err != preview.ErrForbidden {
		t.Fatalf("non-admin must not publish public: %v", err)
	}
	if _, err := svc.SetScope(ctx, admin, "art_1", preview.ScopePublic); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authorize(ctx, "art_1", auth.Principal{}); err != nil {
		t.Fatalf("admin-published public must allow anonymous: %v", err)
	}
}
