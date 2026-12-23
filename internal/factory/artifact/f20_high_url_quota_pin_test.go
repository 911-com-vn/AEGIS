package artifact

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"testing"
	"time"
)

func f20HighIDGen() func() string {
	n := 0
	return func() string {
		n++
		return fmt.Sprintf("F20HIGH%019d", n)
	}
}

func f20HighFixedNow() time.Time { return time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC) }

func f20HighService(counter *int) *Service {
	return &Service{
		Store: NewMemoryArtifactStore(),
		Blobs: NewMemoryBlobStore(),
		Now:   f20HighFixedNow,
		IDGen: func() string {
			*counter++
			return fmt.Sprintf("F20HIGHSVC%016d", *counter)
		},
	}
}

func f20HighPlanInput(content string) UploadInput {
	return UploadInput{
		WorkspaceID: "ws_f20_a", FactoryID: "fac_f20_a", WorkItemID: "wi_f20_1",
		Kind: KindPlan, Title: "Plan", ContentType: "text/markdown", Content: []byte(content),
		CreatedBy: "usr_f20_admin", PrincipalID: "usr_f20_admin",
	}
}

func TestF20HighValidateURLPolicy(t *testing.T) {
	t.Setenv("AEGIS_ARTIFACT_HOST_ALLOWLIST", "github.com,preview.example,.cdn.example")
	t.Setenv("AEGIS_ARTIFACT_ALLOW_LOOPBACK_DEV", "")

	valid := []string{
		"https://github.com/acme/app/pull/1",
		"https://github.com/acme/app",
		"https://preview.example/sandbox/1",
		"https://a.cdn.example/x",
	}
	for _, raw := range valid {
		if err := ValidateURL(raw); err != nil {
			t.Errorf("ValidateURL(%q) = %v, want nil", raw, err)
		}
	}

	bad := []string{
		"http://github.com/acme/app/pull/1",
		"https://evil.example/x",
		"https://github.com.evil.example/x",
		"https://user:pass@github.com/x",
		"https://127.0.0.1/x",
		"https://localhost/x",
		"https://[::1]/x",
		"https://10.0.0.5/x",
		"https://169.254.169.254/latest/meta-data/",
		"https://github.com:8443/x",
		"https://2130706433/x",
		"https://0x7f000001/x",
		"javascript:alert(1)",
		"https://github.com/a b",
		"https://github.com/a\\b",
		" https://github.com/x",
		"ftp://github.com/x",
	}
	for _, raw := range bad {
		if err := ValidateURL(raw); !errors.Is(err, ErrURLNotAllowed) {
			t.Errorf("ValidateURL(%q) = %v, want ErrURLNotAllowed", raw, err)
		}
	}
	if err := ValidateURL("   "); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("ValidateURL(blank) = %v, want ErrInvalidInput", err)
	}

	// Loopback is only allowed behind the explicit dev flag.
	t.Setenv("AEGIS_ARTIFACT_ALLOW_LOOPBACK_DEV", "1")
	for _, raw := range []string{"http://127.0.0.1:3000/preview", "https://localhost/preview"} {
		if err := ValidateURL(raw); err != nil {
			t.Errorf("dev loopback ValidateURL(%q) = %v, want nil", raw, err)
		}
	}
	if err := ValidateURL("https://127.0.0.1.evil.example/x"); !errors.Is(err, ErrURLNotAllowed) {
		t.Errorf("dev flag must not loosen non-loopback hosts: %v", err)
	}
	if err := ValidateURL("https://evil.example/x"); !errors.Is(err, ErrURLNotAllowed) {
		t.Errorf("dev flag must not loosen host allowlist: %v", err)
	}
}

func TestF20HighParsePRLinkURL(t *testing.T) {
	t.Setenv("AEGIS_ARTIFACT_HOST_ALLOWLIST", "github.com,preview.example")
	t.Setenv("AEGIS_ARTIFACT_ALLOW_LOOPBACK_DEV", "")

	ref, err := ParsePRLinkURL("https://github.com/acme/app/pull/12")
	if err != nil {
		t.Fatalf("canonical PR URL rejected: %v", err)
	}
	if ref.Host != "github.com" || ref.Repo != "acme/app" || ref.Number != 12 || ref.CanonicalURL != "https://github.com/acme/app/pull/12" {
		t.Fatalf("ref = %+v", ref)
	}
	ref2, err := ParsePRLinkURL("https://github.com/acme/app/pull/12/")
	if err != nil || ref2.CanonicalURL != "https://github.com/acme/app/pull/12" {
		t.Fatalf("trailing slash ref = %+v err=%v", ref2, err)
	}

	bad := []string{
		"https://github.com/acme/app/pull/0",
		"https://github.com/acme/app/pull/012",
		"https://github.com/acme/app/pull/12?x=1",
		"https://github.com/acme/app/pull/12#discussion",
		"https://github.com/acme/app/issues/12",
		"https://github.com/acme/app/pull/12/extra",
		"https://github.com/acme/app",
		"https://preview.example/acme/app/pull/12",
		"https://github.com/../app/pull/12",
		"http://github.com/acme/app/pull/12",
	}
	for _, raw := range bad {
		if _, err := ParsePRLinkURL(raw); !errors.Is(err, ErrURLNotAllowed) {
			t.Errorf("ParsePRLinkURL(%q) = %v, want ErrURLNotAllowed", raw, err)
		}
	}
}

func TestF20HighArtifactQuotaAndPinAndGC(t *testing.T) {
	ctx := context.Background()
	t.Setenv("AEGIS_ARTIFACT_HOST_ALLOWLIST", "github.com,preview.example")
	t.Setenv("AEGIS_ARTIFACT_ALLOW_LOOPBACK_DEV", "")

	c1 := 0
	svc := f20HighService(&c1)
	svc.MaxCount = 1
	if _, _, err := svc.Upload(ctx, f20HighPlanInput("# Plan one"), ""); err != nil {
		t.Fatalf("first upload: %v", err)
	}
	if _, _, err := svc.Upload(ctx, f20HighPlanInput("# Plan two"), ""); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("second upload error = %v, want ErrQuotaExceeded", err)
	}

	c2 := 0
	svcBytes := f20HighService(&c2)
	svcBytes.MaxTotalBytes = int64(len("# Plan one"))
	if _, _, err := svcBytes.Upload(ctx, f20HighPlanInput("# Plan one"), ""); err != nil {
		t.Fatalf("exact-fit upload: %v", err)
	}
	if _, _, err := svcBytes.Upload(ctx, f20HighPlanInput("# xy"), ""); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("over-bytes upload error = %v, want ErrQuotaExceeded", err)
	}

	c3 := 0
	svcPin := f20HighService(&c3)
	pin := &CapabilityPin{WorkspaceID: "ws_f20_a", FactoryID: "fac_f20_a", WorkItemID: "wi_f20_1", RunID: "run_f20_1"}
	in := f20HighPlanInput("# Pinned plan")
	in.WorkItemID = ""
	in.Pin = pin
	a, _, err := svcPin.Upload(ctx, in, "")
	if err != nil {
		t.Fatalf("pinned upload: %v", err)
	}
	if a.WorkItemID != "wi_f20_1" || a.Meta["run_id"] != "run_f20_1" {
		t.Fatalf("pin was not applied to the artifact: %+v", a)
	}
	if !pin.MatchesArtifact(a) {
		t.Fatal("matching pin does not accept its own artifact")
	}
	otherRun := &CapabilityPin{WorkspaceID: "ws_f20_a", FactoryID: "fac_f20_a", WorkItemID: "wi_f20_1", RunID: "run_f20_2"}
	if otherRun.MatchesArtifact(a) {
		t.Fatal("pin for a different run matched the artifact")
	}
	otherStage := &CapabilityPin{WorkspaceID: "ws_f20_a", FactoryID: "fac_f20_a", WorkItemID: "wi_f20_1", StageRunID: "sr_f20_1"}
	if otherStage.MatchesArtifact(a) {
		t.Fatal("pin for a stage run matched an artifact with no stage run")
	}

	mismatchItem := f20HighPlanInput("# Pinned plan two")
	mismatchItem.WorkItemID = "wi_f20_2"
	mismatchItem.Pin = pin
	if _, _, err := svcPin.Upload(ctx, mismatchItem, ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("pin work_item mismatch error = %v, want ErrForbidden", err)
	}
	incomplete := &CapabilityPin{WorkspaceID: "ws_f20_a", FactoryID: "fac_f20_a", WorkItemID: "wi_f20_1"}
	incInput := f20HighPlanInput("# Incomplete pin")
	incInput.Pin = incomplete
	if _, _, err := svcPin.Upload(ctx, incInput, ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("incomplete pin error = %v, want ErrForbidden", err)
	}
	wrongFactory := *pin
	wrongFactory.FactoryID = "fac_f20_other"
	wfInput := f20HighPlanInput("# Wrong factory pin")
	wfInput.Pin = &wrongFactory
	if _, _, err := svcPin.Upload(ctx, wfInput, ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("pin factory mismatch error = %v, want ErrForbidden", err)
	}

	c4 := 0
	svcGC := f20HighService(&c4)
	sharedBlobs := svcGC.Blobs.(*MemoryBlobStore)
	a1in := f20HighPlanInput("# Shared blob")
	a1in.StageRunID = "sr_f20_1"
	a1, _, err := svcGC.Upload(ctx, a1in, "")
	if err != nil {
		t.Fatal(err)
	}
	a2in := f20HighPlanInput("# Shared blob")
	a2in.StageRunID = "sr_f20_2"
	a2, _, err := svcGC.Upload(ctx, a2in, "")
	if err != nil {
		t.Fatal(err)
	}
	if a1.SHA256 == "" || a1.SHA256 != a2.SHA256 {
		t.Fatalf("expected two artifacts sharing one blob: %q vs %q", a1.SHA256, a2.SHA256)
	}
	if _, err := svcGC.Revoke(ctx, a1.ID, "usr_f20_admin", true); err != nil {
		t.Fatalf("revoke a1: %v", err)
	}
	if rc, err := sharedBlobs.Get(ctx, a1.SHA256); err != nil {
		t.Fatalf("blob deleted while still referenced: %v", err)
	} else {
		_ = rc.Close()
	}
	if _, err := svcGC.Revoke(ctx, a2.ID, "usr_f20_admin", true); err != nil {
		t.Fatalf("revoke a2: %v", err)
	}
	if _, err := sharedBlobs.Get(ctx, a1.SHA256); !errors.Is(err, ErrNotFound) {
		t.Fatalf("blob not deleted after last reference revoked: %v", err)
	}

	c5 := 0
	svcExp := f20HighService(&c5)
	expStore := svcExp.Store.(*MemoryArtifactStore)
	expBlobs := svcExp.Blobs.(*MemoryBlobStore)
	data := []byte("# Expiring plan")
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	if err := expBlobs.Put(ctx, sha, data); err != nil {
		t.Fatal(err)
	}
	past := f20HighFixedNow().Add(-time.Minute)
	if err := expStore.Create(ctx, Artifact{
		ID: "art_f20_expired", WorkspaceID: "ws_f20_a", FactoryID: "fac_f20_a", WorkItemID: "wi_f20_1",
		Kind: KindPlan, Title: "Expired", MimeType: "text/markdown", SizeBytes: int64(len(data)),
		SHA256: sha, StorageKey: sha, Meta: map[string]any{}, CreatedAt: f20HighFixedNow().Add(-time.Hour),
		ExpiresAt: &past,
	}); err != nil {
		t.Fatal(err)
	}
	if err := expStore.Create(ctx, Artifact{
		ID: "art_f20_live", WorkspaceID: "ws_f20_a", FactoryID: "fac_f20_a", WorkItemID: "wi_f20_1",
		Kind: KindPlan, Title: "Live", MimeType: "text/markdown", SizeBytes: int64(len(data)),
		SHA256: sha, StorageKey: sha, Meta: map[string]any{}, CreatedAt: f20HighFixedNow(),
	}); err != nil {
		t.Fatal(err)
	}
	n, err := svcExp.GC(ctx)
	if err != nil || n != 1 {
		t.Fatalf("GC = (%d, %v), want (1, nil)", n, err)
	}
	if _, err := svcExp.Get(ctx, "art_f20_expired"); !errors.Is(err, ErrRevoked) {
		t.Fatalf("expired artifact Get = %v, want ErrRevoked", err)
	}
	if rc, err := expBlobs.Get(ctx, sha); err != nil {
		t.Fatalf("GC deleted blob still referenced by live artifact: %v", err)
	} else {
		_ = rc.Close()
	}
	if _, err := svcExp.Revoke(ctx, "art_f20_live", "usr_f20_admin", true); err != nil {
		t.Fatalf("revoke live: %v", err)
	}
	if _, err := expBlobs.Get(ctx, sha); !errors.Is(err, ErrNotFound) {
		t.Fatalf("blob still present after live artifact revoked: %v", err)
	}
	if n, err := svcExp.GC(ctx); err != nil || n != 0 {
		t.Fatalf("second GC = (%d, %v), want (0, nil)", n, err)
	}
}

func TestF20HighPRLinkCanonicalAndRepoAllowlist(t *testing.T) {
	ctx := context.Background()
	t.Setenv("AEGIS_ARTIFACT_HOST_ALLOWLIST", "github.com,preview.example")
	t.Setenv("AEGIS_ARTIFACT_ALLOW_LOOPBACK_DEV", "")
	c := 0
	svc := f20HighService(&c)
	svc.PRRepoAllowlist = []string{"acme/*"}
	base := UploadInput{
		WorkspaceID: "ws_f20_a", FactoryID: "fac_f20_a", WorkItemID: "wi_f20_1",
		Kind: KindPRLink, Title: "PR",
		URL:         "https://github.com/acme/app/pull/3",
		Meta:        map[string]any{"branch": "aegis/wi_1"},
		PrincipalID: "usr_f20_admin",
	}
	a, _, err := svc.Upload(ctx, base, "")
	if err != nil {
		t.Fatalf("valid PR link rejected: %v", err)
	}
	if a.URL != "https://github.com/acme/app/pull/3" || a.Meta["repo"] != "acme/app" || a.Meta["number"] != 3 {
		t.Fatalf("canonical attribution wrong: %+v", a)
	}

	badRepo := base
	badRepo.URL = "https://github.com/other/app/pull/3"
	badRepo.Meta = map[string]any{"branch": "aegis/wi_1"}
	if _, _, err := svc.Upload(ctx, badRepo, ""); !errors.Is(err, ErrURLNotAllowed) {
		t.Fatalf("repo outside allowlist error = %v, want ErrURLNotAllowed", err)
	}

	metaRepoMismatch := base
	metaRepoMismatch.URL = "https://github.com/acme/app/pull/4"
	metaRepoMismatch.Meta = map[string]any{"repo": "evil/app"}
	if _, _, err := svc.Upload(ctx, metaRepoMismatch, ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("meta repo mismatch error = %v, want ErrInvalidInput", err)
	}
	metaNumberMismatch := base
	metaNumberMismatch.URL = "https://github.com/acme/app/pull/5"
	metaNumberMismatch.Meta = map[string]any{"number": 99}
	if _, _, err := svc.Upload(ctx, metaNumberMismatch, ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("meta number mismatch error = %v, want ErrInvalidInput", err)
	}
	queryURL := base
	queryURL.URL = "https://github.com/acme/app/pull/6?redirect=evil"
	queryURL.Meta = map[string]any{}
	if _, _, err := svc.Upload(ctx, queryURL, ""); !errors.Is(err, ErrURLNotAllowed) {
		t.Fatalf("PR URL with query error = %v, want ErrURLNotAllowed", err)
	}

	if err := svc.Store.Create(ctx, Artifact{
		ID: "art_f20_evil", WorkspaceID: "ws_f20_a", FactoryID: "fac_f20_a", WorkItemID: "wi_f20_1",
		Kind: KindPreviewURL, Title: "evil", URL: "http://169.254.169.254/latest/meta-data/",
		Meta: map[string]any{}, CreatedAt: f20HighFixedNow(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := svc.Content(ctx, "art_f20_evil"); !errors.Is(err, ErrURLNotAllowed) {
		t.Fatalf("Content of untrusted stored link = %v, want ErrURLNotAllowed", err)
	}
	if err := svc.Store.Create(ctx, Artifact{
		ID: "art_f20_badpr", WorkspaceID: "ws_f20_a", FactoryID: "fac_f20_a", WorkItemID: "wi_f20_1",
		Kind: KindPRLink, Title: "bad pr", URL: "https://github.com/acme/app/pull/7?x=1",
		Meta: map[string]any{}, CreatedAt: f20HighFixedNow(),
	}); err != nil {
		t.Fatal(err)
	}
	_, rc, _, _, err := svc.Content(ctx, "art_f20_badpr")
	if !errors.Is(err, ErrURLNotAllowed) {
		if rc != nil {
			_, _ = io.Copy(io.Discard, rc)
			_ = rc.Close()
		}
		t.Fatalf("Content of non-canonical PR link = %v, want ErrURLNotAllowed", err)
	}
}
