// tests/integration/f20_artifacts_test.go — F20 artifact lifecycle and MIME/
// size/revocation enforcement (load-bearing rule R29, D7 record-only preview).
package integration

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/factory/artifact"
)

func f20UploadJSON(t *testing.T, f *f20Fixture, token, factoryID, idem string, body map[string]any) (int, []byte) {
	t.Helper()
	var buf bytes.Buffer
	_ = json.NewEncoder(&buf).Encode(body)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/factories/"+factoryID+"/artifacts", &buf)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	if idem != "" {
		req.Header.Set("Idempotency-Key", idem)
	}
	resp, err := f.app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func f20UploadMultipart(t *testing.T, f *f20Fixture, token string, kind string, filename string, content []byte, contentType string) (int, []byte) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("kind", kind)
	_ = mw.WriteField("work_item_id", "wi_f20_1")
	_ = mw.WriteField("title", "Evidence")
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(content)
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/factories/"+f20FactoryA+"/artifacts", &buf)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := f.app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func TestF20ArtifactsUploadContentRevoke410(t *testing.T) {
	f := f20NewFixture(t)
	token := f20Token(t, f, f20HumanAdmin(f20WorkspaceA))
	status, body := f20UploadJSON(t, f, token, f20FactoryA, "f20-idem-1", map[string]any{
		"kind": "plan", "work_item_id": "wi_f20_1", "title": "Plan",
		"content": "# Plan\nContact alice@example.com",
	})
	if status != http.StatusCreated {
		t.Fatalf("upload status=%d body=%s", status, body)
	}
	var created struct {
		Artifact artifact.Artifact `json:"artifact"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatal(err)
	}
	a := created.Artifact
	if a.SHA256 == "" || a.Meta["redacted"] != true || a.MimeType != "text/markdown" {
		t.Fatalf("artifact = %+v", a)
	}
	// Idempotency replay -> 200 with same ID.
	status, body = f20UploadJSON(t, f, token, f20FactoryA, "f20-idem-1", map[string]any{
		"kind": "plan", "work_item_id": "wi_f20_1", "title": "Plan",
		"content": "# Plan\nContact alice@example.com",
	})
	if status != http.StatusOK || !strings.Contains(string(body), a.ID) {
		t.Fatalf("idempotency status=%d body=%s", status, body)
	}
	// List filter + get metadata.
	status, body = f20Do(t, f.app, http.MethodGet,
		"/api/v1/factories/"+f20FactoryA+"/artifacts?work_item_id=wi_f20_1&kind=plan", token, nil)
	if status != http.StatusOK || !strings.Contains(string(body), a.ID) {
		t.Fatalf("list status=%d body=%s", status, body)
	}
	// Content: auth + nosniff + redacted body + Range.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/artifacts/"+a.ID+"/content", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Range", "bytes=0-1")
	resp, err := f.app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent || resp.Header.Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(resp.Header.Get("Content-Disposition"), "attachment") || string(data) != "# " {
		t.Fatalf("content status=%d nosniff=%q disp=%q body=%q", resp.StatusCode,
			resp.Header.Get("X-Content-Type-Options"), resp.Header.Get("Content-Disposition"), data)
	}
	// Revoke -> 410 on content and metadata, hidden from list.
	status, _ = f20Do(t, f.app, http.MethodPost, "/api/v1/artifacts/"+a.ID+"/revoke", token, nil)
	if status != http.StatusOK {
		t.Fatalf("revoke status=%d", status)
	}
	status, _ = f20Do(t, f.app, http.MethodGet, "/api/v1/artifacts/"+a.ID+"/content", token, nil)
	if status != http.StatusGone {
		t.Fatalf("revoked content status=%d, want 410", status)
	}
	status, _ = f20Do(t, f.app, http.MethodGet, "/api/v1/artifacts/"+a.ID, token, nil)
	if status != http.StatusGone {
		t.Fatalf("revoked metadata status=%d, want 410", status)
	}
}

func TestF20ArtifactMIMEAndSizeLimits(t *testing.T) {
	f := f20NewFixture(t)
	token := f20Token(t, f, f20HumanAdmin(f20WorkspaceA))
	// 415: HTML/SVG disguised as text/PNG.
	status, body := f20UploadMultipart(t, f, token, "plan", "plan.md", []byte("<html><script>alert(1)</script></html>"), "text/plain")
	if status != http.StatusUnsupportedMediaType || !strings.Contains(string(body), "artifact.unsupported_media_type") {
		t.Fatalf("html status=%d body=%s", status, body)
	}
	status, _ = f20UploadMultipart(t, f, token, "screenshot", "shot.png", []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), "image/png")
	if status != http.StatusUnsupportedMediaType {
		t.Fatalf("svg status=%d", status)
	}
	// 200: real PNG signature, inline disposition.
	status, body = f20UploadMultipart(t, f, token, "screenshot", "shot.png", []byte("\x89PNG\r\n\x1a\n"+"payload"), "application/octet-stream")
	if status != http.StatusCreated {
		t.Fatalf("png status=%d body=%s", status, body)
	}
	var created struct {
		Artifact artifact.Artifact `json:"artifact"`
	}
	_ = json.Unmarshal(body, &created)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/artifacts/"+created.Artifact.ID+"/content", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := f.app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.Header.Get("Content-Disposition") != "inline" || resp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("png headers disp=%q type=%q", resp.Header.Get("Content-Disposition"), resp.Header.Get("Content-Type"))
	}
	// 413: content exceeding configured cap.
	t.Setenv("AEGIS_ARTIFACT_MAX_BYTES", "64")
	status, body = f20UploadJSON(t, f, token, f20FactoryA, "", map[string]any{
		"kind": "plan", "work_item_id": "wi_f20_1", "content": strings.Repeat("x", 200),
	})
	if status != http.StatusRequestEntityTooLarge || !strings.Contains(string(body), "artifact.too_large") {
		t.Fatalf("oversize status=%d body=%s", status, body)
	}
	// 400: work item belongs to another factory.
	status, body = f20UploadJSON(t, f, token, f20FactoryA, "", map[string]any{
		"kind": "plan", "work_item_id": "wi_f20_b", "content": "# cross",
	})
	if status != http.StatusBadRequest || !strings.Contains(string(body), "artifact.work_item_mismatch") {
		t.Fatalf("work item mismatch status=%d body=%s", status, body)
	}
}

func TestF20ArtifactPRLinkAndPreviewRecordOnly(t *testing.T) {
	t.Setenv("AEGIS_ARTIFACT_HOST_ALLOWLIST", "github.com,preview.example")
	f := f20NewFixture(t)
	token := f20Token(t, f, f20HumanAdmin(f20WorkspaceA))
	status, body := f20UploadJSON(t, f, token, f20FactoryA, "", map[string]any{
		"kind": "pr_link", "work_item_id": "wi_f20_1",
		"url":  "https://github.com/acme/app/pull/12",
		"meta": map[string]any{"repo": "acme/app", "number": 12, "branch": "aegis/wi_wi_f20_1"},
	})
	if status != http.StatusCreated {
		t.Fatalf("pr_link status=%d body=%s", status, body)
	}
	if len(f.prUpserter.calls) != 1 || f.prUpserter.calls[0].Repo != "acme/app" || f.prUpserter.calls[0].Number != 12 {
		t.Fatalf("pr_link did not upsert PR: %+v", f.prUpserter.calls)
	}
	var created struct {
		Artifact artifact.Artifact `json:"artifact"`
	}
	_ = json.Unmarshal(body, &created)
	// Link content -> 302 to URL.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/artifacts/"+created.Artifact.ID+"/content", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := f.app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "https://github.com/acme/app/pull/12" {
		t.Fatalf("link redirect status=%d loc=%q", resp.StatusCode, resp.Header.Get("Location"))
	}
	// preview_url record-only (D7): no proxy/tunnel, https required.
	status, body = f20UploadJSON(t, f, token, f20FactoryA, "", map[string]any{
		"kind": "preview_url", "work_item_id": "wi_f20_1",
		"url": "https://preview.example/sandbox/1", "meta": map[string]any{"scope": "private"},
	})
	if status != http.StatusCreated || strings.Contains(string(body), "proxy") {
		t.Fatalf("preview_url status=%d body=%s", status, body)
	}
	_ = json.Unmarshal(body, &created)
	if created.Artifact.SHA256 != "" || created.Artifact.StorageKey != "" {
		t.Fatalf("preview_url must not store blob content: %+v", created.Artifact)
	}
}
