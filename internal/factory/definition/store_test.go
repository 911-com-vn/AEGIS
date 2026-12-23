package definition

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestStoreULIDFormatAndUniqueness(t *testing.T) {
	seen := make(map[string]bool, 64)
	for i := 0; i < 64; i++ {
		fid, err := NewFactoryID()
		if err != nil {
			t.Fatalf("NewFactoryID: %v", err)
		}
		if !IsValidFactoryID(fid) {
			t.Fatalf("invalid factory id generated: %q", fid)
		}
		if seen[fid] {
			t.Fatalf("duplicate factory id generated: %q", fid)
		}
		seen[fid] = true

		did, err := NewDefinitionID()
		if err != nil {
			t.Fatalf("NewDefinitionID: %v", err)
		}
		if !IsValidDefinitionID(did) {
			t.Fatalf("invalid definition id generated: %q", did)
		}
		if seen[did] {
			t.Fatalf("duplicate definition id generated: %q", did)
		}
		seen[did] = true
	}

	if IsValidFactoryID("fac_invalid") || IsValidDefinitionID("fdef_invalid") {
		t.Fatalf("expected short IDs to be rejected")
	}
	if IsValidFactoryID("fdef_" + strings.Repeat("0", 26)) {
		t.Fatalf("expected wrong prefix to be rejected")
	}
}

func TestStoreValidateFactoryInput(t *testing.T) {
	validManaged := CreateFactoryInput{
		WorkspaceID: "ws_1",
		Name:        "Payments",
		Alias:       "payments",
		Source:      "managed",
		CreatedBy:   "usr_1",
	}
	norm, err := normalizeAndValidateFactoryInput(validManaged)
	if err != nil {
		t.Fatalf("unexpected error for valid managed input: %v", err)
	}
	if norm.SyncMode != "manual" || norm.GitRef != "main" {
		t.Fatalf("unexpected defaults: %+v", norm)
	}

	cases := []struct {
		name string
		in   CreateFactoryInput
	}{
		{"missing workspace", CreateFactoryInput{Name: "x", Alias: "ab", Source: "managed", CreatedBy: "u"}},
		{"bad alias uppercase/space", CreateFactoryInput{WorkspaceID: "w", Name: "x", Alias: "bad alias", Source: "managed", CreatedBy: "u"}},
		{"git missing repo", CreateFactoryInput{WorkspaceID: "w", Name: "x", Alias: "ab", Source: "git", CreatedBy: "u"}},
		{"git non-github host", CreateFactoryInput{WorkspaceID: "w", Name: "x", Alias: "ab", Source: "git", GitRepo: "gitlab.com:acme/app", CreatedBy: "u"}},
		{"managed with git_repo", CreateFactoryInput{WorkspaceID: "w", Name: "x", Alias: "ab", Source: "managed", GitRepo: "github.com:acme/app", CreatedBy: "u"}},
		{"managed with on_merge", CreateFactoryInput{WorkspaceID: "w", Name: "x", Alias: "ab", Source: "managed", SyncMode: "on_merge", CreatedBy: "u"}},
		{"unsafe git_path", CreateFactoryInput{WorkspaceID: "w", Name: "x", Alias: "ab", Source: "git", GitRepo: "github.com:acme/app", GitPath: "../x", CreatedBy: "u"}},
		{"missing created_by", CreateFactoryInput{WorkspaceID: "w", Name: "x", Alias: "ab", Source: "managed"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := normalizeAndValidateFactoryInput(tc.in); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
		})
	}
}

func TestStoreValidateSnapshotInput(t *testing.T) {
	fid, _ := NewFactoryID()
	did, _ := NewDefinitionID()
	sha64 := strings.Repeat("a", 64)
	sha40 := strings.Repeat("b", 40)

	valid := Snapshot{
		ID:            did,
		FactoryID:     fid,
		WorkspaceID:   "ws_1",
		SHA256:        sha64,
		SchemaVersion: "0.2.0",
		Origin:        "git",
		GitCommit:     sha40,
		AppliedBy:     "usr_1",
	}
	if err := validateSnapshotInput(valid, ValidatorVersion); err != nil {
		t.Fatalf("unexpected error for valid git snapshot: %v", err)
	}

	badCases := []struct {
		name string
		mut  func(*Snapshot)
	}{
		{"bad factory id", func(s *Snapshot) { s.FactoryID = "bad" }},
		{"bad sha256", func(s *Snapshot) { s.SHA256 = "not-sha" }},
		{"git missing commit", func(s *Snapshot) { s.Origin = "git"; s.GitCommit = "" }},
		{"managed with commit", func(s *Snapshot) { s.Origin = "managed"; s.GitCommit = sha40 }},
		{"invalid origin", func(s *Snapshot) { s.Origin = "unknown" }},
		{"missing applied_by", func(s *Snapshot) { s.AppliedBy = "" }},
		{"bad parent id", func(s *Snapshot) { s.ParentID = "bad" }},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			s := valid
			tc.mut(&s)
			if err := validateSnapshotInput(s, ValidatorVersion); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput, got %v", err)
			}
		})
	}
}

func TestStoreListFactoriesEmptyWorkspaceFailClosed(t *testing.T) {
	s := NewPostgresStore(nil)
	items, next, err := s.ListFactories(context.Background(), nil, "", 20)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(items) != 0 || next != "" {
		t.Fatalf("expected empty list and cursor, got items=%d next=%q", len(items), next)
	}
}

func TestStoreCursorRoundTrip(t *testing.T) {
	fid, _ := NewFactoryID()
	ts := time.Now().UTC().Truncate(time.Nanosecond)
	cur := encodeFactoryCursor(ts, fid)
	gotTS, gotID, err := decodeFactoryCursor(cur)
	if err != nil {
		t.Fatalf("decodeFactoryCursor: %v", err)
	}
	if !gotTS.Equal(ts) || gotID != fid {
		t.Fatalf("cursor mismatch: got (%v, %s), want (%v, %s)", gotTS, gotID, ts, fid)
	}
	if _, _, err := decodeFactoryCursor("bad-cursor"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for invalid cursor, got %v", err)
	}
}

func TestPostgresStoreIntegration(t *testing.T) {
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		dsn = os.Getenv("AEGIS_PG_DSN")
	}
	if dsn == "" {
		t.Skip("skipping Postgres integration test: AEGIS_TEST_PG / AEGIS_PG_DSN not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("pgxpool.New: %v", err)
	}
	defer pool.Close()

	store := NewPostgresStore(pool)
	f, err := store.CreateFactory(ctx, CreateFactoryInput{
		WorkspaceID: "ws_test_" + strings.ToLower(strings.TrimPrefix(mustFactoryID(t), "fac_"))[:8],
		Name:        "Store Test",
		Alias:       "store-test-" + strings.ToLower(strings.TrimPrefix(mustFactoryID(t), "fac_"))[:8],
		Source:      "managed",
		CreatedBy:   "usr_test",
	})
	if err != nil {
		t.Fatalf("CreateFactory: %v", err)
	}

	tx, err := store.BeginTx(ctx)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	defer tx.Rollback(ctx)

	sha := Hash([]File{{Path: "factory.yaml", Content: "schemaVersion: \"0.2.0\"\nname: demo\n"}})
	// Cross-workspace snapshot must be rejected.
	_, err = store.CreateDefinition(ctx, tx, Snapshot{
		FactoryID:     f.ID,
		WorkspaceID:   "ws_other",
		SHA256:        sha,
		SchemaVersion: "0.2.0",
		Origin:        "managed",
		AppliedBy:     "usr_test",
		Files:         []File{{Path: "factory.yaml", SHA256: sha, MediaType: "application/yaml", Content: "schemaVersion: \"0.2.0\"\n"}},
		Summary:       Summary{Name: "demo", SchemaVersion: "0.2.0"},
	}, ValidatorVersion, "bad ws")
	if !errors.Is(err, ErrWorkspaceMismatch) {
		t.Fatalf("expected ErrWorkspaceMismatch, got %v", err)
	}

	snap, err := store.CreateDefinition(ctx, tx, Snapshot{
		FactoryID:     f.ID,
		WorkspaceID:   f.WorkspaceID,
		SHA256:        sha,
		SchemaVersion: "0.2.0",
		Origin:        "managed",
		AppliedBy:     "usr_test",
		Files:         []File{{Path: "factory.yaml", SHA256: sha, MediaType: "application/yaml", Content: "schemaVersion: \"0.2.0\"\n"}},
		Summary:       Summary{Name: "demo", SchemaVersion: "0.2.0"},
	}, ValidatorVersion, "initial")
	if err != nil {
		t.Fatalf("CreateDefinition: %v", err)
	}
	if snap.Seq != 1 {
		t.Fatalf("expected seq=1, got %d", snap.Seq)
	}
	if err := store.SetActiveDefinition(ctx, tx, f.ID, snap.ID, ""); err != nil {
		t.Fatalf("SetActiveDefinition: %v", err)
	}
	if err := store.SetActiveDefinition(ctx, tx, f.ID, snap.ID, "fdef_"+strings.Repeat("0", 26)); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict for mismatched expected_active_id, got %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	active, err := store.ActiveDefinition(ctx, f.ID)
	if err != nil {
		t.Fatalf("ActiveDefinition: %v", err)
	}
	if active.ID != snap.ID {
		t.Fatalf("expected active=%s, got %s", snap.ID, active.ID)
	}
	if _, err := store.pool.Exec(ctx, `UPDATE factory_definitions SET message = 'hack' WHERE id = $1`, snap.ID); err == nil {
		t.Fatalf("expected UPDATE on factory_definitions to fail due to immutability trigger")
	}
	if _, err := store.pool.Exec(ctx, `DELETE FROM factory_definitions WHERE id = $1`, snap.ID); err == nil {
		t.Fatalf("expected DELETE on factory_definitions to fail due to immutability trigger")
	}
}

func mustFactoryID(t *testing.T) string {
	t.Helper()
	id, err := NewFactoryID()
	if err != nil {
		t.Fatalf("NewFactoryID: %v", err)
	}
	return id
}
