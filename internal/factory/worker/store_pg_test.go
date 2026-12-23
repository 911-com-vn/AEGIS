package worker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMigration0018Static(t *testing.T) {
	migPath := filepath.Join("..", "..", "..", "db", "migrations", "0018_worker_runtime.sql")
	raw, err := os.ReadFile(migPath)
	if err != nil {
		t.Fatalf("read migration 0018: %v", err)
	}
	sql := string(raw)

	required := []string{
		"CREATE TABLE IF NOT EXISTS worker_snapshots",
		"CREATE TABLE IF NOT EXISTS worker_invocations",
		"^wsnap_[0-9A-HJKMNP-TV-Z]{26}$",
		"^winv_[0-9A-HJKMNP-TV-Z]{26}$",
		"UNIQUE (work_item_id, worker_name)",
		"worker_invocations_run_uidx",
		"worker_snapshots_factory_idx",
		"worker_invocations_work_item_idx",
		"worker_invocations_stage_run_idx",
		"worker_invocations_active_idx",
		"ON DELETE CASCADE",
		"ON DELETE SET NULL",
		"CHECK (state IN ('queued','running','succeeded','failed','cancelled'))",
		"CHECK (isolation IN ('container','gvisor','microvm'))",
		"workload_jti",
	}
	for _, r := range required {
		if !strings.Contains(sql, r) {
			t.Errorf("migration 0018 missing required clause: %q", r)
		}
	}

	// Must not alter F16 tables or drop tables.
	upper := strings.ToUpper(sql)
	if strings.Contains(upper, "ALTER TABLE") {
		t.Errorf("migration 0018 must not ALTER existing tables")
	}
	if strings.Contains(upper, "DROP TABLE") {
		t.Errorf("migration 0018 must be up-only (no DROP TABLE)")
	}
}

func TestWorkerULIDAndDigest(t *testing.T) {
	seen := make(map[string]bool)
	for i := 0; i < 32; i++ {
		sid, err := NewWorkerSnapshotID()
		if err != nil || !IsValidSnapshotID(sid) || seen[sid] {
			t.Fatalf("bad snapshot id: id=%q err=%v", sid, err)
		}
		seen[sid] = true

		iid, err := NewWorkerInvocationID()
		if err != nil || !IsValidInvocationID(iid) || seen[iid] {
			t.Fatalf("bad invocation id: id=%q err=%v", iid, err)
		}
		seen[iid] = true
	}

	eff := EffectiveConfig{WorkerName: "dev", WorkerRole: "implement", Engine: EngineClaude}
	s1 := Skill{Name: "alpha", Scope: "shared", SHA256: strings.Repeat("a", 64)}
	s2 := Skill{Name: "beta", Scope: "worker", SHA256: strings.Repeat("b", 64)}
	d1, err := SnapshotDigest(eff, "Do work", []Skill{s1, s2})
	if err != nil {
		t.Fatalf("SnapshotDigest: %v", err)
	}
	d2, err := SnapshotDigest(eff, "Do work", []Skill{s2, s1})
	if err != nil {
		t.Fatalf("SnapshotDigest reversed: %v", err)
	}
	if d1 != d2 {
		t.Fatalf("expected order-independent digest, got %s != %s", d1, d2)
	}
	if len(d1) != 64 {
		t.Fatalf("expected 64-char sha256, got %d", len(d1))
	}
}

func TestWorkerStoreValidation(t *testing.T) {
	sid, _ := NewWorkerSnapshotID()
	iid, _ := NewWorkerInvocationID()
	sha64 := strings.Repeat("c", 64)

	validSnap := WorkerSnapshot{
		ID:             sid,
		WorkItemID:     "wi_01J00000000000000000000000",
		FactoryID:      "fac_01J00000000000000000000000",
		DefinitionID:   "fdef_01J00000000000000000000000",
		WorkerName:     "dev",
		WorkerRole:     "implement",
		Engine:         EngineClaude,
		SnapshotSHA256: sha64,
		Instructions:   "inst",
	}
	if err := validateSnapshot(validSnap); err != nil {
		t.Fatalf("unexpected error for valid snapshot: %v", err)
	}
	badSnap := validSnap
	badSnap.ID = "bad"
	if err := validateSnapshot(badSnap); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	}

	validInv := WorkerInvocation{
		ID:               iid,
		WorkItemID:       validSnap.WorkItemID,
		WorkerSnapshotID: sid,
		WorkerName:       "dev",
		RunID:            "run_01J00000000000000000000000",
		TaskID:           "tsk_01J00000000000000000000000",
		State:            "queued",
		Engine:           EngineClaude,
		Isolation:        IsolationGVisor,
		PromptSHA256:     sha64,
		PromptTokensEst:  100,
	}
	if err := validateInvocation(validInv); err != nil {
		t.Fatalf("unexpected error for valid invocation: %v", err)
	}
	badInv := validInv
	badInv.Isolation = "invalid"
	if err := validateInvocation(badInv); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for bad isolation, got %v", err)
	}
	badState := validInv
	badState.State = "pending"
	if err := validateInvocation(badState); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for bad state, got %v", err)
	}
}

func TestPostgresWorkerStoreIntegration(t *testing.T) {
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
	if _, err := store.GetSnapshot(ctx, "wi_01J00000000000000000000000", "nonexistent"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}
