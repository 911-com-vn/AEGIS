//go:build integration

package knowledge

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

func TestPgRetrieveNearestAndPIISkip(t *testing.T) {
	testcontainers.SkipIfProviderIsNotHealthy(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	ctr, err := postgres.Run(ctx, "pgvector/pgvector:pg16",
		postgres.WithDatabase("aegis"),
		postgres.WithUsername("aegis"),
		postgres.WithPassword("aegis"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).
				WithStartupTimeout(60*time.Second),
		),
	)
	if err != nil {
		t.Skipf("postgres container: %v", err)
	}
	t.Cleanup(func() { _ = ctr.Terminate(context.Background()) })

	dsn, err := ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}

	sqlBytes, err := os.ReadFile(findMigration(t))
	if err != nil {
		t.Fatal(err)
	}

	p, err := NewPgProvider(ctx, dsn, HashEmbedder{})
	if err != nil {
		t.Fatalf("NewPgProvider: %v", err)
	}
	t.Cleanup(func() { p.Close() })
	if _, err := p.pool.Exec(ctx, string(sqlBytes)); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	if err := p.Ingest(ctx, Record{
		WorkspaceID: "ws_a",
		Vault:       "wiki",
		Body:        "composite index on orders created_at",
		Source:      "run_1",
	}); err != nil {
		t.Fatalf("ingest a: %v", err)
	}
	if err := p.Ingest(ctx, Record{
		WorkspaceID: "ws_a",
		Vault:       "wiki",
		Body:        "unrelated gardening advice about roses",
		Source:      "run_2",
	}); err != nil {
		t.Fatalf("ingest b: %v", err)
	}

	snips, err := p.Retrieve(ctx, RetrieveQuery{
		WorkspaceID: "ws_a",
		Query:       "composite index on orders created_at",
	})
	if err != nil {
		t.Fatalf("retrieve: %v", err)
	}
	if len(snips) == 0 {
		t.Fatal("expected at least one snippet")
	}
	if snips[0].Text != "composite index on orders created_at" {
		t.Fatalf("nearest=%q", snips[0].Text)
	}

	if err := p.Ingest(ctx, Record{
		WorkspaceID: "ws_a",
		Vault:       "wiki",
		Body:        "leak ada@example.com in the log",
		Source:      "run_3",
	}); err != nil {
		t.Fatalf("pii ingest err %v (want nil skip)", err)
	}
	var n int
	if err := p.pool.QueryRow(ctx, `SELECT count(*) FROM knowledge_records WHERE body LIKE '%ada@example.com%'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("pii rows=%d want 0", n)
	}
}

func findMigration(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	// Glob rather than hard-code the version prefix: migrations are renumbered
	// when their order has to be corrected, and a test that pins the number
	// breaks for a reason that has nothing to do with the code under test.
	for i := 0; i < 8; i++ {
		matches, _ := filepath.Glob(filepath.Join(dir, "db", "migrations", "*_knowledge_records.sql"))
		if len(matches) > 0 {
			return matches[0]
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	t.Fatal("db/migrations/*_knowledge_records.sql not found")
	return ""
}
