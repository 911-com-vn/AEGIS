package preview

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/auth"
)

type stubDoer struct {
	lastURL string
	body    string
}

func (d *stubDoer) Do(req *http.Request) (*http.Response, error) {
	d.lastURL = req.URL.String()
	return &http.Response{
		StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/html"}},
		Body: io.NopCloser(strings.NewReader(d.body)), Request: req,
	}, nil
}

func principal(id, ws string, admin bool) auth.Principal {
	p := auth.Principal{ID: id, Kind: auth.KindHuman, Workspaces: []string{ws}}
	if admin {
		p.Flags = []string{"agent.admin.console"}
	}
	return p
}

func TestPreviewScopeAuthAndRegisteredUpstreamOnly(t *testing.T) {
	ctx := context.Background()
	st := NewMemoryStore()
	doer := &stubDoer{body: "<html>preview</html>"}
	svc := NewService(Config{Store: st, Doer: doer})
	if err := st.RegisterUpstream(ctx, Upstream{
		ID: "up_sandbox_1", WorkspaceID: "ws_a", Kind: "sandbox", BaseURL: "https://sandbox.example.internal/app",
	}); err != nil {
		t.Fatal(err)
	}
	creator := principal("usr_alice", "ws_a", false)
	teammate := principal("usr_bob", "ws_a", false)
	outsider := principal("usr_carol", "ws_b", false)
	admin := principal("usr_admin", "ws_a", true)

	// Non-admin cannot publish public.
	if _, err := svc.RegisterTarget(ctx, creator, RegisterInput{
		ArtifactID: "art_1", WorkspaceID: "ws_a", CreatorID: creator.ID,
		UpstreamID: "up_sandbox_1", Scope: ScopePublic,
	}); err != ErrForbidden {
		t.Fatalf("non-admin public publish must fail: %v", err)
	}
	// Unregistered upstream cannot be bound.
	if _, err := svc.RegisterTarget(ctx, creator, RegisterInput{
		ArtifactID: "art_x", WorkspaceID: "ws_a", CreatorID: creator.ID,
		UpstreamID: "up_evil", Scope: ScopePrivate,
	}); err != ErrUpstreamNotRegistered {
		t.Fatalf("unregistered upstream must fail: %v", err)
	}
	// Private scope: creator only.
	tgt, err := svc.RegisterTarget(ctx, creator, RegisterInput{
		ArtifactID: "art_1", WorkspaceID: "ws_a", CreatorID: creator.ID,
		UpstreamID: "up_sandbox_1", Scope: ScopePrivate,
	})
	if err != nil || tgt.Scope != ScopePrivate {
		t.Fatalf("register: %+v err=%v", tgt, err)
	}
	if _, err := svc.Proxy(ctx, "art_1", "/index.html", teammate); err != ErrForbidden {
		t.Fatalf("private must deny teammate: %v", err)
	}
	resp, err := svc.Proxy(ctx, "art_1", "/index.html", creator)
	if err != nil || resp.StatusCode != 200 || string(resp.Body) != "<html>preview</html>" {
		t.Fatalf("creator proxy: %+v err=%v", resp, err)
	}
	if doer.lastURL != "https://sandbox.example.internal/app/index.html" ||
		resp.Header.Get("X-Content-Type-Options") != "nosniff" ||
		resp.Header.Get("Cache-Control") != "private, no-store" {
		t.Fatalf("upstream or security headers wrong: url=%s hdr=%+v", doer.lastURL, resp.Header)
	}
	// Arbitrary URL in path is rejected (SSRF).
	if _, err := svc.Proxy(ctx, "art_1", "https://evil.example/x", creator); err != ErrInvalidInput {
		t.Fatalf("arbitrary URL must fail: %v", err)
	}
	if _, err := svc.Proxy(ctx, "art_1", "/../secret", creator); err != ErrInvalidInput {
		t.Fatalf("path traversal must fail: %v", err)
	}
	// Team scope: workspace members only.
	if _, err := svc.SetScope(ctx, creator, "art_1", ScopeTeam); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authorize(ctx, "art_1", outsider); err != ErrForbidden {
		t.Fatalf("team must deny outsider: %v", err)
	}
	if _, err := svc.Authorize(ctx, "art_1", teammate); err != nil {
		t.Fatalf("team must allow teammate: %v", err)
	}
	// Public scope: only admin publish.
	if _, err := svc.SetScope(ctx, creator, "art_1", ScopePublic); err != ErrForbidden {
		t.Fatalf("non-admin must not publish public: %v", err)
	}
	pub, err := svc.SetScope(ctx, admin, "art_1", ScopePublic)
	if err != nil || pub.PublishedBy != admin.ID {
		t.Fatalf("admin publish: %+v err=%v", pub, err)
	}
	if _, err := svc.Authorize(ctx, "art_1", auth.Principal{}); err != nil {
		t.Fatalf("public must allow anonymous: %v", err)
	}
}
