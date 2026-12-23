package artifact

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type fakePRUpserter struct {
	calls []PRLinkInput
}

func (p *fakePRUpserter) UpsertPRLink(in PRLinkInput) {
	p.calls = append(p.calls, in)
}

var artSeq uint64

func artService() (*Service, *MemoryArtifactStore, *fakePRUpserter) {
	store := NewMemoryArtifactStore()
	prs := &fakePRUpserter{}
	s := &Service{
		Store: store, Blobs: NewMemoryBlobStore(), PRs: prs,
		Now: func() time.Time { return time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC) },
		IDGen: func() string {
			return fmt.Sprintf("TESTULID%017d", atomic.AddUint64(&artSeq, 1))
		},
	}
	return s, store, prs
}

func TestArtifactUploadContentRevokeAndIdempotency(t *testing.T) {
	s, store, _ := artService()
	ctx := context.Background()
	in := UploadInput{
		WorkspaceID: "ws_1", FactoryID: "fac_1", WorkItemID: "wi_1",
		Kind: KindPlan, Title: "Plan", ContentType: "text/markdown",
		Content:   []byte("# Plan\nContact alice@example.com"),
		CreatedBy: "usr_alice", PrincipalID: "usr_alice",
	}
	a, replay, err := s.Upload(ctx, in, "idem-1")
	if err != nil || replay {
		t.Fatalf("upload = %+v replay=%v err=%v", a, replay, err)
	}
	if a.SHA256 == "" || a.MimeType != "text/markdown" || a.Meta["redacted"] != true {
		t.Fatalf("artifact = %+v", a)
	}
	if !strings.HasPrefix(a.ID, "art_TESTULID") {
		t.Fatalf("id = %s", a.ID)
	}
	_, body, mime, disp, err := s.Content(ctx, a.ID)
	if err != nil || body == nil || mime != "text/markdown" || !strings.Contains(disp, "attachment") {
		t.Fatalf("content mime=%s disp=%s err=%v", mime, disp, err)
	}
	data, _ := io.ReadAll(body)
	_ = body.Close()
	if strings.Contains(string(data), "alice@example.com") || !strings.Contains(string(data), "***") {
		t.Fatalf("text not redacted: %q", string(data))
	}
	// Idempotency replay returns same artifact and 200.
	again, replay, err := s.Upload(ctx, in, "idem-1")
	if err != nil || !replay || again.ID != a.ID {
		t.Fatalf("idempotency = %+v replay=%v err=%v", again, replay, err)
	}
	// sha256 dedupe without idempotency key.
	dedup, replay, err := s.Upload(ctx, in, "")
	if err != nil || !replay || dedup.ID != a.ID {
		t.Fatalf("dedupe = %+v replay=%v err=%v", dedup, replay, err)
	}
	// Revoke by non-creator -> forbidden; by creator -> 410 on content.
	if _, err := s.Revoke(ctx, a.ID, "usr_bob", false); !errors.Is(err, ErrForbidden) {
		t.Fatalf("non-creator revoke = %v", err)
	}
	if _, err := s.Revoke(ctx, a.ID, "usr_alice", false); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := s.Content(ctx, a.ID); !errors.Is(err, ErrRevoked) {
		t.Fatalf("revoked content = %v, want ErrRevoked", err)
	}
	items, _, err := s.List(ctx, ListFilter{FactoryID: "fac_1", Kind: KindPlan})
	if err != nil || len(items) != 0 {
		t.Fatalf("revoked artifact appeared in list: %+v err=%v", items, err)
	}
	_ = store
}

func TestArtifactMIMEAllowlistAndSize(t *testing.T) {
	s, _, _ := artService()
	ctx := context.Background()
	base := UploadInput{WorkspaceID: "ws_1", FactoryID: "fac_1", WorkItemID: "wi_1",
		CreatedBy: "usr_alice", PrincipalID: "usr_alice"}
	// HTML disguised as plan -> 415
	in := base
	in.Kind, in.ContentType, in.Content = KindPlan, "text/plain", []byte("<html><script>alert(1)</script></html>")
	if _, _, err := s.Upload(ctx, in, ""); !errors.Is(err, ErrUnsupportedMediaType) {
		t.Fatalf("html = %v, want 415", err)
	}
	// SVG disguised as screenshot -> 415
	in = base
	in.Kind, in.ContentType, in.Content = KindScreenshot, "image/png", []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`)
	if _, _, err := s.Upload(ctx, in, ""); !errors.Is(err, ErrUnsupportedMediaType) {
		t.Fatalf("svg = %v, want 415", err)
	}
	// PNG bytes as screenshot -> 200
	in = base
	in.Kind, in.ContentType, in.Content = KindScreenshot, "application/octet-stream", []byte("\x89PNG\r\n\x1a\n"+"fake-image-bytes")
	a, _, err := s.Upload(ctx, in, "")
	if err != nil || a.MimeType != "image/png" {
		t.Fatalf("png = %+v err=%v", a, err)
	}
	_, _, mime, disp, err := s.Content(ctx, a.ID)
	if err != nil || mime != "image/png" || disp != "inline" {
		t.Fatalf("png content mime=%s disp=%s err=%v", mime, disp, err)
	}
	// Oversize text -> 413
	old := os.Getenv("AEGIS_ARTIFACT_MAX_BYTES")
	_ = os.Setenv("AEGIS_ARTIFACT_MAX_BYTES", "100")
	defer os.Setenv("AEGIS_ARTIFACT_MAX_BYTES", old)
	in = base
	in.Kind, in.ContentType, in.Content = KindPlan, "text/markdown", []byte(strings.Repeat("x", 200))
	if _, _, err := s.Upload(ctx, in, ""); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("oversize = %v, want 413", err)
	}
}

func TestArtifactLinksPreviewAndPRLinkUpsert(t *testing.T) {
	t.Setenv("AEGIS_ARTIFACT_HOST_ALLOWLIST", "github.com,preview.example")
	s, _, prs := artService()
	ctx := context.Background()
	pr, _, err := s.Upload(ctx, UploadInput{
		WorkspaceID: "ws_1", FactoryID: "fac_1", WorkItemID: "wi_1",
		Kind: KindPRLink, URL: "https://github.com/acme/app/pull/42",
		Meta:      map[string]any{"repo": "acme/app", "number": 42, "branch": "aegis/wi_wi_1"},
		CreatedBy: "usr_alice", PrincipalID: "usr_alice",
	}, "")
	if err != nil || len(prs.calls) != 1 || prs.calls[0].Repo != "acme/app" || prs.calls[0].Number != 42 {
		t.Fatalf("pr_link = %+v calls=%+v err=%v", pr, prs.calls, err)
	}
	got, body, _, _, err := s.Content(ctx, pr.ID)
	if err != nil || body != nil || got.URL == "" {
		t.Fatalf("pr_link content = %+v body=%v err=%v", got, body, err)
	}
	// preview_url is record-only, https required.
	if _, _, err := s.Upload(ctx, UploadInput{
		WorkspaceID: "ws_1", FactoryID: "fac_1", WorkItemID: "wi_1",
		Kind: KindPreviewURL, URL: "http://evil.example/preview",
		CreatedBy: "usr_alice", PrincipalID: "usr_alice",
	}, ""); err == nil {
		t.Fatal("non-loopback http preview_url accepted")
	}
	prev, _, err := s.Upload(ctx, UploadInput{
		WorkspaceID: "ws_1", FactoryID: "fac_1", WorkItemID: "wi_1",
		Kind: KindPreviewURL, URL: "https://preview.example/sandbox/1",
		Meta:      map[string]any{"label": "dev", "scope": "private"},
		CreatedBy: "usr_alice", PrincipalID: "usr_alice",
	}, "")
	if err != nil || prev.URL == "" || prev.SHA256 != "" {
		t.Fatalf("preview_url = %+v err=%v", prev, err)
	}
}

func TestLocalBlobStoreContentAddressed(t *testing.T) {
	root := filepath.Join(t.TempDir(), "artifacts")
	store := NewLocalBlobStore(root)
	data := []byte("# report\n")
	h := sha256Hex(data)
	if err := store.Put(context.Background(), h, data); err != nil {
		t.Fatal(err)
	}
	r, err := store.Get(context.Background(), h)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(r)
	_ = r.Close()
	if string(got) != string(data) {
		t.Fatalf("blob mismatch: %q", got)
	}
	if _, err := store.Get(context.Background(), strings.Repeat("0", 64)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown blob = %v", err)
	}
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
