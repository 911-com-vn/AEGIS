// tests/integration/factory_definition_immutability_test.go — enforces load-bearing rule R16.
//
// R16: factory_definitions is immutable and every definition is validated by the
// same validator before apply; the active pointer changes only inside a tx after
// successful validation.
//
// Three layers:
//  1. a static check of db/migrations/0016_factories.sql that always runs;
//  2. a REST check that an invalid definition is refused before any snapshot
//     is written (the same validator gates apply);
//  3. a PostgreSQL check (needs AEGIS_TEST_PG / AEGIS_PG_DSN) that the
//     immutability triggers, the unique seq and the deferred active-pointer FK
//     really behave that way on a live database.
//
// The in-memory fakes and the HTTP helpers live in
// factory_definition_authz_test.go (same Go package).
package integration

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// fxMigrationPath is the F15 migration, relative to this package directory.
	fxMigrationPath = "../../db/migrations/0016_factories.sql"

	// fxTestSchema is the throwaway schema the PostgreSQL test applies the
	// migration into; it is dropped again in the cleanup.
	fxTestSchema = "aegis_f15_immutability"
)

// ---- 1. static migration contract ----------------------------------------

// TestFactoryDefinitionMigrationIsImmutable is the always-on half of R16: the
// shipped migration must carry the triggers, the unique seq and the deferred
// active-pointer FK.
func TestFactoryDefinitionMigrationIsImmutable(t *testing.T) {
	path := filepath.Join(fxMigrationPath)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	sql := string(raw)

	required := []struct {
		name string
		want []string
	}{
		{"immutability trigger function", []string{"factory_definitions_block_mutation"}},
		{"before update trigger", []string{"CREATE TRIGGER factory_definitions_no_update", "BEFORE UPDATE ON factory_definitions"}},
		{"before delete trigger", []string{"CREATE TRIGGER factory_definitions_no_delete", "BEFORE DELETE ON factory_definitions"}},
		{"before truncate trigger", []string{"CREATE TRIGGER factory_definitions_no_truncate", "BEFORE TRUNCATE ON factory_definitions"}},
		{"unique snapshot seq", []string{"UNIQUE (factory_id, seq)"}},
		{"deferred active pointer fk", []string{"factories_definition_fk", "DEFERRABLE INITIALLY DEFERRED"}},
		{"unique alias per workspace", []string{"CREATE UNIQUE INDEX IF NOT EXISTS factories_workspace_alias_uidx"}},
		{"sha256 check", []string{"sha256 ~ '^[0-9a-f]{64}$'"}},
		{"positive seq check", []string{"seq > 0"}},
		{"origin check", []string{"origin IN ('managed','git','rollback')"}},
		{"revoke note (finding F7)", []string{"REVOKE UPDATE, DELETE, TRUNCATE"}},
	}
	for _, req := range required {
		for _, want := range req.want {
			if !strings.Contains(sql, want) {
				t.Errorf("%s: migration %s does not contain %q", req.name, path, want)
			}
		}
	}

	// R7: a shipped migration is up-only, it must not drop tables.
	for _, forbidden := range []string{"DROP TABLE", "DROP COLUMN"} {
		if strings.Contains(sql, forbidden) {
			t.Errorf("migration %s contains %q; shipped migrations are up-only (R7)", path, forbidden)
		}
	}
}

// ---- 2. the same validator gates apply ------------------------------------

// TestFactoryDefinitionApplyRejectsInvalidDefinition proves that an invalid
// definition never reaches the database: the shared validator refuses it and
// no snapshot row is created.
func TestFactoryDefinitionApplyRejectsInvalidDefinition(t *testing.T) {
	store := newFakeFactoryStore()
	store.seed(definition.Factory{
		ID: fxFactoryID, WorkspaceID: fxWorkspaceA, Name: "Demo factory",
		Alias: "demo-factory", Source: "managed", SyncMode: "manual",
		CreatedBy: "usr_alice",
	})
	app, idp := newFactoryApp(t, store)
	token := fxToken(t, idp, fxHuman(fxWorkspaceA))

	// The fixture references a worker that does not exist (E0401).
	files := fxFixtureFiles(t, "invalid/E0401_REF_WORKER_MISSING")
	if len(files) == 0 {
		t.Fatal("fixture invalid/E0401_REF_WORKER_MISSING is empty")
	}

	status, body := fxDo(t, app, http.MethodPost,
		"/api/v1/factories/"+fxFactoryID+"/definitions/apply", token,
		map[string]any{"source": "managed", "files": files})
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422 (body=%s)", status, string(body))
	}
	if code := fxErrorCode(t, body); code != "definition_invalid" {
		t.Errorf("error code = %q, want definition_invalid (body=%s)", code, string(body))
	}

	store.mu.Lock()
	created := store.createDef
	store.mu.Unlock()
	if created != 0 {
		t.Errorf("invalid definition created %d snapshot(s); apply must not persist unvalidated bytes", created)
	}
}

// ---- 3. live PostgreSQL --------------------------------------------------

// fxPGDSN returns the PostgreSQL DSN of the test database, or skips.
func fxPGDSN(t *testing.T) string {
	t.Helper()
	if dsn := strings.TrimSpace(os.Getenv("AEGIS_PG_DSN")); dsn != "" {
		return dsn
	}
	if dsn := strings.TrimSpace(os.Getenv("AEGIS_TEST_PG")); dsn != "" {
		return dsn
	}
	t.Skip("no PostgreSQL for the R16 immutability check: set AEGIS_TEST_PG (or AEGIS_PG_DSN) to a disposable database; the static migration check above still runs")
	return ""
}

// TestFactoryDefinitionsAreImmutableOnPostgres applies migration 0016 on a clean
// schema and proves the snapshot table really rejects UPDATE, DELETE and
// TRUNCATE, keeps (factory_id, seq) unique, keeps the alias unique per
// workspace and defers the active-pointer FK.
func TestFactoryDefinitionsAreImmutableOnPostgres(t *testing.T) {
	dsn := fxPGDSN(t)
	ctx := context.Background()

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("pgx.Connect: %v", err)
	}
	defer conn.Close(ctx)

	// Clean schema for this test only.
	if _, err := conn.Exec(ctx, "DROP SCHEMA IF EXISTS "+fxTestSchema+" CASCADE"); err != nil {
		t.Fatalf("drop schema: %v", err)
	}
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+fxTestSchema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+fxTestSchema+" CASCADE")
	})
	if _, err := conn.Exec(ctx, "SET search_path TO "+fxTestSchema); err != nil {
		t.Fatalf("set search_path: %v", err)
	}

	// Apply the shipped F15 migrations into the throwaway schema.
	for _, mig := range []string{fxMigrationPath, "../../db/migrations/0043_factory_ops_controls.sql"} {
		raw, err := os.ReadFile(filepath.Join(mig))
		if err != nil {
			t.Fatalf("read migration %s: %v", mig, err)
		}
		if _, err := conn.Exec(ctx, string(raw)); err != nil {
			t.Fatalf("apply %s: %v", mig, err)
		}
	}

	// A pool bound to the test schema, so the real store can be used.
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	if cfg.ConnConfig.RuntimeParams == nil {
		cfg.ConnConfig.RuntimeParams = map[string]string{}
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = fxTestSchema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("pgxpool: %v", err)
	}
	defer pool.Close()

	store := definition.NewPostgresStore(pool)

	// A real factory and a real snapshot through the real store.
	f, err := store.CreateFactory(ctx, definition.CreateFactoryInput{
		WorkspaceID: fxWorkspaceA, Name: "Demo factory", Alias: "demo-factory",
		Source: "managed", SyncMode: "manual", CreatedBy: "usr_alice",
	})
	if err != nil {
		t.Fatalf("create factory: %v", err)
	}
	if !definition.IsValidFactoryID(f.ID) {
		t.Fatalf("factory id %q is not a valid fac_ id", f.ID)
	}

	snap := definition.Snapshot{
		FactoryID: f.ID, WorkspaceID: fxWorkspaceA, SHA256: strings.Repeat("a", 64),
		SchemaVersion: "0.2.0", Origin: "managed", AppliedBy: "usr_alice",
		Files: []definition.File{},
	}
	tx, err := store.BeginTx(ctx)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	created, err := store.CreateDefinition(ctx, tx, snap, definition.ValidatorVersion, "first")
	if err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("create definition: %v", err)
	}
	if created.Seq != 1 {
		t.Errorf("first snapshot seq = %d, want 1", created.Seq)
	}
	if err := store.SetActiveDefinition(ctx, tx, f.ID, created.ID, ""); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("set active definition: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}

	// The active pointer moved inside the transaction only.
	active, err := store.ActiveDefinition(ctx, f.ID)
	if err != nil {
		t.Fatalf("active definition: %v", err)
	}
	if active.ID != created.ID {
		t.Errorf("active definition = %q, want %q", active.ID, created.ID)
	}

	// R16: the snapshot table is immutable.
	if _, err := pool.Exec(ctx, "UPDATE factory_definitions SET sha256 = $2 WHERE id = $1",
		created.ID, strings.Repeat("b", 64)); err == nil {
		t.Error("UPDATE on factory_definitions succeeded; the immutability trigger is missing")
	}
	if _, err := pool.Exec(ctx, "DELETE FROM factory_definitions WHERE id = $1", created.ID); err == nil {
		t.Error("DELETE on factory_definitions succeeded; the immutability trigger is missing")
	}
	if _, err := pool.Exec(ctx, "TRUNCATE factory_definitions"); err == nil {
		t.Error("TRUNCATE on factory_definitions succeeded; the immutability trigger is missing")
	}

	// The snapshot is still there after the rejected mutations.
	still, err := store.Snapshot(ctx, created.ID)
	if err != nil {
		t.Fatalf("snapshot vanished: %v", err)
	}
	if still.SHA256 != snap.SHA256 {
		t.Errorf("sha256 = %q, want %q", still.SHA256, snap.SHA256)
	}

	// The next snapshot gets the next seq, never a duplicate.
	tx2, err := store.BeginTx(ctx)
	if err != nil {
		t.Fatalf("begin tx2: %v", err)
	}
	second, err := store.CreateDefinition(ctx, tx2, definition.Snapshot{
		FactoryID: f.ID, WorkspaceID: fxWorkspaceA, SHA256: strings.Repeat("c", 64),
		SchemaVersion: "0.2.0", Origin: "managed", AppliedBy: "usr_alice",
		Files: []definition.File{},
	}, definition.ValidatorVersion, "second")
	if err != nil {
		_ = tx2.Rollback(ctx)
		t.Fatalf("create second definition: %v", err)
	}
	if second.Seq != 2 {
		t.Errorf("second snapshot seq = %d, want 2", second.Seq)
	}
	if err := tx2.Commit(ctx); err != nil {
		t.Fatalf("commit tx2: %v", err)
	}

	// A duplicate (factory_id, seq) is rejected by the database.
	dup := `INSERT INTO factory_definitions (
		id, factory_id, workspace_id, seq, sha256, schema_version, validator_version,
		origin, files, summary, applied_by)
		VALUES ($1,$2,$3,1,$4,$5,$6,$7,'[]'::jsonb,'{}'::jsonb,$8)`
	if _, err := pool.Exec(ctx, dup,
		"fdef_0123456789ABCDEFGHJKMNPQRS", f.ID, fxWorkspaceA, strings.Repeat("d", 64),
		"0.2.0", definition.ValidatorVersion, "managed", "usr_alice"); err == nil {
		t.Error("a duplicate (factory_id, seq) was accepted; the unique constraint is missing")
	}

	// The alias is unique per workspace.
	if _, err := store.CreateFactory(ctx, definition.CreateFactoryInput{
		WorkspaceID: fxWorkspaceA, Name: "Duplicate alias", Alias: "demo-factory",
		Source: "managed", SyncMode: "manual", CreatedBy: "usr_alice",
	}); err == nil {
		t.Error("a duplicate alias in the same workspace was accepted; the unique index is missing")
	} else if !errors.Is(err, definition.ErrAliasExists) {
		t.Logf("duplicate alias error = %v (want definition.ErrAliasExists)", err)
	}

	// The active-pointer FK is deferred, so it is checked at commit.
	var deferrable, deferred bool
	if err := pool.QueryRow(ctx, `SELECT condeferrable, condeferred FROM pg_constraint
		WHERE conname = 'factories_definition_fk'`).Scan(&deferrable, &deferred); err != nil {
		t.Fatalf("read factories_definition_fk: %v", err)
	}
	if !deferrable || !deferred {
		t.Errorf("factories_definition_fk: deferrable=%v deferred=%v, want both true", deferrable, deferred)
	}

	// A wrong expected_active_id is a conflict, not a silent overwrite.
	tx3, err := store.BeginTx(ctx)
	if err != nil {
		t.Fatalf("begin tx3: %v", err)
	}
	err = store.SetActiveDefinition(ctx, tx3, f.ID, second.ID, "fdef_0123456789ABCDEFGHJKMNPQRS")
	_ = tx3.Rollback(ctx)
	if !errors.Is(err, definition.ErrConflict) {
		t.Errorf("stale expected_active_id error = %v, want definition.ErrConflict", err)
	}
}
