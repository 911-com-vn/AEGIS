// tests/integration/f20_high_artifact_guard_test.go — F20-F5 regression tests:
// URL/PR link lockdown, no 302 to an untrusted stored link, quota over HTTP and
// capability JWT pinning (workspace/factory/work_item/run).
package integration

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/factory/artifact"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/go-jose/go-jose/v3"
	"github.com/gofiber/fiber/v3"
)

func f20HighCapIssuer(t *testing.T) *capability.JWTIssuer {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.RS256, Key: priv},
		(&jose.SignerOptions{}).WithType("JWT"),
	)
	if err != nil {
		t.Fatalf("jose.NewSigner: %v", err)
	}
	return capability.NewJWTIssuer(signer, &priv.PublicKey, "aegis:f20-test", "aegis:f20-artifacts")
}

func f20HighCapClaims(runID string) capability.Claims {
	now := time.Now()
	return capability.Claims{
		Subject: "usr_f20_admin", Workspace: f20WorkspaceA,
		Scope: capability.Scope{"artifact.write"}, RiskClass: capability.RiskRead,
		Depth: 0, MaxDepth: 2,
		IssuedAt: now.Add(-time.Minute), ExpiresAt: now.Add(10 * time.Minute),
		FactoryID: f20FactoryA, WorkItemID: "wi_f20_1", RunID: runID,
	}
}

func f20HighCapToken(t *testing.T, issuer *capability.JWTIssuer, claims capability.Claims) string {
	t.Helper()
	tok, err := issuer.Issue(context.Background(), claims)
	if err != nil {
		t.Fatalf("issue capability: %v", err)
	}
	return tok
}

func f20HighDoCap(t *testing.T, app *fiber.App, method, path, token, capTok string, body any) (int, []byte) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if capTok != "" {
		req.Header.Set("X-Aegis-Capability", capTok)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func TestF20HighArtifactURLLockdownAndNoUntrustedRedirect(t *testing.T) {
	t.Setenv("AEGIS_ARTIFACT_HOST_ALLOWLIST", "github.com,preview.example")
	t.Setenv("AEGIS_ARTIFACT_ALLOW_LOOPBACK_DEV", "")
	f := f20NewFixture(t)
	token := f20Token(t, f, f20HumanAdmin(f20WorkspaceA))

	status, body := f20UploadJSON(t, f, token, f20FactoryA, "", map[string]any{
		"kind": "pr_link", "work_item_id": "wi_f20_1", "url": "http://github.com/acme/app/pull/1",
	})
	if status != http.StatusBadRequest || !strings.Contains(string(body), "artifact.url_not_allowed") {
		t.Fatalf("http PR link status=%d body=%s", status, body)
	}
	status, body = f20UploadJSON(t, f, token, f20FactoryA, "", map[string]any{
		"kind": "pr_link", "work_item_id": "wi_f20_1", "url": "https://evil.example/acme/app/pull/1",
	})
	if status != http.StatusBadRequest || !strings.Contains(string(body), "artifact.url_not_allowed") {
		t.Fatalf("evil host PR link status=%d body=%s", status, body)
	}
	status, body = f20UploadJSON(t, f, token, f20FactoryA, "", map[string]any{
		"kind": "pr_link", "work_item_id": "wi_f20_1", "url": "https://github.com/acme/app/pull/3",
		"meta": map[string]any{"repo": "evil/app"},
	})
	if status != http.StatusBadRequest || !strings.Contains(string(body), "artifact.invalid_input") {
		t.Fatalf("meta repo mismatch status=%d body=%s", status, body)
	}
	status, body = f20UploadJSON(t, f, token, f20FactoryA, "", map[string]any{
		"kind": "pr_link", "work_item_id": "wi_f20_1", "url": "https://github.com/acme/app/pull/3",
		"meta": map[string]any{"number": 99},
	})
	if status != http.StatusBadRequest || !strings.Contains(string(body), "artifact.invalid_input") {
		t.Fatalf("meta number mismatch status=%d body=%s", status, body)
	}
	status, body = f20UploadJSON(t, f, token, f20FactoryA, "", map[string]any{
		"kind": "preview_url", "work_item_id": "wi_f20_1", "url": "https://127.0.0.1:8443/preview",
	})
	if status != http.StatusBadRequest || !strings.Contains(string(body), "artifact.url_not_allowed") {
		t.Fatalf("loopback preview status=%d body=%s", status, body)
	}
	status, body = f20UploadJSON(t, f, token, f20FactoryA, "", map[string]any{
		"kind": "preview_url", "work_item_id": "wi_f20_1", "url": "https://preview.example/sandbox/1",
	})
	if status != http.StatusCreated {
		t.Fatalf("allowlisted preview status=%d body=%s", status, body)
	}

	for _, tc := range []struct{ id, kind, target string }{
		{"art_f20_high_evil1", artifact.KindPreviewURL, "http://169.254.169.254/latest/meta-data/"},
		{"art_f20_high_evil2", artifact.KindPRLink, "https://github.com/acme/app/pull/4?redirect=evil"},
	} {
		if err := f.artService.Store.Create(context.Background(), artifact.Artifact{
			ID: tc.id, WorkspaceID: f20WorkspaceA, FactoryID: f20FactoryA, WorkItemID: "wi_f20_1",
			Kind: tc.kind, Title: "untrusted", URL: tc.target, Meta: map[string]any{}, CreatedAt: f.now,
		}); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodGet, "/api/v1/artifacts/"+tc.id+"/content", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := f.app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		out, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusConflict || !strings.Contains(string(out), "artifact.link_untrusted") {
			t.Fatalf("%s: status=%d body=%s, want 409 artifact.link_untrusted", tc.id, resp.StatusCode, out)
		}
		if loc := resp.Header.Get("Location"); loc != "" {
			t.Fatalf("%s: untrusted link produced Location=%q", tc.id, loc)
		}
	}
}

func TestF20HighArtifactQuotaHTTP(t *testing.T) {
	f := f20NewFixture(t)
	token := f20Token(t, f, f20HumanAdmin(f20WorkspaceA))
	status, body := f20UploadJSON(t, f, token, f20FactoryA, "", map[string]any{
		"kind": "plan", "work_item_id": "wi_f20_1", "title": "One", "content": "# Plan one",
	})
	if status != http.StatusCreated {
		t.Fatalf("first upload status=%d body=%s", status, body)
	}
	f.artService.MaxCount = 1
	status, body = f20UploadJSON(t, f, token, f20FactoryA, "", map[string]any{
		"kind": "plan", "work_item_id": "wi_f20_1", "title": "Two", "content": "# Plan two",
	})
	if status != http.StatusTooManyRequests || !strings.Contains(string(body), "artifact.quota_exceeded") {
		t.Fatalf("count quota status=%d body=%s", status, body)
	}
	f.artService.MaxCount = 0
	f.artService.MaxTotalBytes = 5
	status, body = f20UploadJSON(t, f, token, f20FactoryA, "", map[string]any{
		"kind": "plan", "work_item_id": "wi_f20_1", "title": "Big", "content": "# Big plan body",
	})
	if status != http.StatusTooManyRequests || !strings.Contains(string(body), "artifact.quota_exceeded") {
		t.Fatalf("byte quota status=%d body=%s", status, body)
	}
}

func TestF20HighArtifactCapabilityPinHTTP(t *testing.T) {
	f := f20NewFixture(t)
	f.workItems.items["wi_f20_2"] = workitem.WorkItem{ID: "wi_f20_2", FactoryID: f20FactoryA, WorkspaceID: f20WorkspaceA}
	admin := f20HumanAdmin(f20WorkspaceA)
	token := f20Token(t, f, admin)
	issuer := f20HighCapIssuer(t)
	f.deps.CapabilityVerifier = issuer
	f20RebuildRoutes(f)

	pinned := f20HighCapToken(t, issuer, f20HighCapClaims("run_f20_1"))

	status, body := f20HighDoCap(t, f.app, http.MethodPost, "/api/v1/factories/"+f20FactoryA+"/artifacts",
		token, pinned, map[string]any{"kind": "plan", "title": "Pinned", "content": "# Pinned plan"})
	if status != http.StatusCreated {
		t.Fatalf("pinned upload status=%d body=%s", status, body)
	}
	var created struct {
		Artifact artifact.Artifact `json:"artifact"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatal(err)
	}
	a := created.Artifact
	if a.WorkItemID != "wi_f20_1" || a.Meta["run_id"] != "run_f20_1" {
		t.Fatalf("artifact not bound to pin: %+v", a)
	}

	status, body = f20HighDoCap(t, f.app, http.MethodPost, "/api/v1/factories/"+f20FactoryA+"/artifacts",
		token, pinned, map[string]any{"kind": "plan", "work_item_id": "wi_f20_2", "content": "# Cross item"})
	if status != http.StatusForbidden || !strings.Contains(string(body), "artifact.capability_scope_denied") {
		t.Fatalf("cross work item status=%d body=%s", status, body)
	}
	status, body = f20HighDoCap(t, f.app, http.MethodPost, "/api/v1/factories/"+f20FactoryA+"/artifacts",
		token, pinned, map[string]any{"kind": "plan", "run_id": "run_other", "content": "# Cross run"})
	if status != http.StatusForbidden || !strings.Contains(string(body), "artifact.capability_scope_denied") {
		t.Fatalf("cross run status=%d body=%s", status, body)
	}
	status, body = f20HighDoCap(t, f.app, http.MethodPost, "/api/v1/factories/"+f20FactoryA+"/artifacts",
		token, "not-a-jwt", map[string]any{"kind": "plan", "content": "# Bad token"})
	if status != http.StatusUnauthorized || !strings.Contains(string(body), "artifact.capability_invalid") {
		t.Fatalf("invalid capability status=%d body=%s", status, body)
	}

	unpinnedClaims := f20HighCapClaims("")
	unpinnedClaims.RunID = ""
	unpinned := f20HighCapToken(t, issuer, unpinnedClaims)
	status, body = f20HighDoCap(t, f.app, http.MethodPost, "/api/v1/factories/"+f20FactoryA+"/artifacts",
		token, unpinned, map[string]any{"kind": "plan", "content": "# Unpinned"})
	if status != http.StatusForbidden || !strings.Contains(string(body), "artifact.capability_unpinned") {
		t.Fatalf("unpinned capability status=%d body=%s", status, body)
	}

	wrongSubject := f20HighCapClaims("run_f20_1")
	wrongSubject.Subject = "usr_f20_other"
	status, body = f20HighDoCap(t, f.app, http.MethodPost, "/api/v1/factories/"+f20FactoryA+"/artifacts",
		token, f20HighCapToken(t, issuer, wrongSubject), map[string]any{"kind": "plan", "content": "# Wrong subject"})
	if status != http.StatusForbidden || !strings.Contains(string(body), "artifact.capability_scope_denied") {
		t.Fatalf("wrong subject status=%d body=%s", status, body)
	}
	wrongWS := f20HighCapClaims("run_f20_1")
	wrongWS.Workspace = f20WorkspaceB
	status, body = f20HighDoCap(t, f.app, http.MethodPost, "/api/v1/factories/"+f20FactoryA+"/artifacts",
		token, f20HighCapToken(t, issuer, wrongWS), map[string]any{"kind": "plan", "content": "# Wrong ws"})
	if status != http.StatusForbidden || !strings.Contains(string(body), "artifact.capability_scope_denied") {
		t.Fatalf("wrong workspace status=%d body=%s", status, body)
	}
	wrongFactory := f20HighCapClaims("run_f20_1")
	wrongFactory.FactoryID = f20FactoryB
	status, body = f20HighDoCap(t, f.app, http.MethodPost, "/api/v1/factories/"+f20FactoryA+"/artifacts",
		token, f20HighCapToken(t, issuer, wrongFactory), map[string]any{"kind": "plan", "content": "# Wrong factory"})
	if status != http.StatusForbidden || !strings.Contains(string(body), "artifact.capability_scope_denied") {
		t.Fatalf("wrong factory status=%d body=%s", status, body)
	}

	status, _ = f20HighDoCap(t, f.app, http.MethodGet, "/api/v1/artifacts/"+a.ID, token, pinned, nil)
	if status != http.StatusOK {
		t.Fatalf("get with matching pin status=%d", status)
	}
	status, _ = f20HighDoCap(t, f.app, http.MethodGet, "/api/v1/artifacts/"+a.ID+"/content", token, pinned, nil)
	if status != http.StatusOK {
		t.Fatalf("content with matching pin status=%d", status)
	}
	otherRun := f20HighCapToken(t, issuer, f20HighCapClaims("run_f20_2"))
	status, _ = f20HighDoCap(t, f.app, http.MethodGet, "/api/v1/artifacts/"+a.ID, token, otherRun, nil)
	if status != http.StatusNotFound {
		t.Fatalf("get with other-run pin status=%d, want 404", status)
	}
	status, _ = f20HighDoCap(t, f.app, http.MethodGet, "/api/v1/artifacts/"+a.ID+"/content", token, otherRun, nil)
	if status != http.StatusNotFound {
		t.Fatalf("content with other-run pin status=%d, want 404", status)
	}

	status, body = f20HighDoCap(t, f.app, http.MethodPost, "/api/v1/factories/"+f20FactoryA+"/artifacts",
		token, "", map[string]any{"kind": "plan", "work_item_id": "wi_f20_2", "title": "Other", "content": "# Other item"})
	if status != http.StatusCreated {
		t.Fatalf("unpinned upload status=%d body=%s", status, body)
	}
	var other struct {
		Artifact artifact.Artifact `json:"artifact"`
	}
	_ = json.Unmarshal(body, &other)

	status, body = f20HighDoCap(t, f.app, http.MethodGet,
		"/api/v1/factories/"+f20FactoryA+"/artifacts", token, pinned, nil)
	if status != http.StatusOK || strings.Contains(string(body), other.Artifact.ID) {
		t.Fatalf("pinned list status=%d leaked other work item=%v body=%s",
			status, strings.Contains(string(body), other.Artifact.ID), body)
	}
	status, body = f20HighDoCap(t, f.app, http.MethodGet,
		"/api/v1/factories/"+f20FactoryA+"/artifacts?work_item_id=wi_f20_2", token, pinned, nil)
	if status != http.StatusForbidden || !strings.Contains(string(body), "artifact.capability_scope_denied") {
		t.Fatalf("pinned list with foreign filter status=%d body=%s", status, body)
	}

	f.deps.CapabilityVerifier = nil
	f20RebuildRoutes(f)
	status, body = f20HighDoCap(t, f.app, http.MethodPost, "/api/v1/factories/"+f20FactoryA+"/artifacts",
		token, pinned, map[string]any{"kind": "plan", "content": "# Nil verifier"})
	if status != http.StatusForbidden || !strings.Contains(string(body), "artifact.capability_unverifiable") {
		t.Fatalf("nil verifier status=%d body=%s", status, body)
	}
}
