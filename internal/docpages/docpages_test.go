package docpages

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aegis/aegis/internal/pages"
)

func openTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("AEGIS_TEST_PG"))
	if dsn == "" {
		t.Skip("AEGIS_TEST_PG not set")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("connect test pg: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func TestPrepareQueryDeduplicatesAndCapsAlternatives(t *testing.T) {
	primary, alts, err := PrepareQuery("  rate   limit ", []string{"Rate Limit", "quota", "QUOTA", "429", "throttle", "extra"})
	if err != nil {
		t.Fatalf("PrepareQuery: %v", err)
	}
	if primary != "rate limit" {
		t.Fatalf("primary = %q, want %q", primary, "rate limit")
	}
	if len(alts) != 3 || alts[0] != "quota" || alts[1] != "429" || alts[2] != "throttle" {
		t.Fatalf("alts = %v", alts)
	}
	if _, _, err := PrepareQuery("   ", nil); err == nil {
		t.Fatalf("expected error for empty query")
	}
}

func TestDocPagesIngestSearchRevisionDriftAndIsolation(t *testing.T) {
	pool := openTestPool(t)
	ctx := context.Background()
	st := New(pool)

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	wsA := "ws_ag12_a_" + suffix
	wsB := "ws_ag12_b_" + suffix
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM page_revisions WHERE page_id IN (SELECT p.id FROM pages p JOIN page_spaces s ON s.id = p.space_id WHERE s.workspace_id IN ($1, $2))`, wsA, wsB)
		_, _ = pool.Exec(ctx, `DELETE FROM pages WHERE space_id IN (SELECT id FROM page_spaces WHERE workspace_id IN ($1, $2))`, wsA, wsB)
		_, _ = pool.Exec(ctx, `DELETE FROM page_spaces WHERE workspace_id IN ($1, $2)`, wsA, wsB)
	})

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "runbooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "runbooks", "deploy.md"), []byte("# Deploy Guide\nAlways run migrations before restarting gatewayd.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "architecture.md"), []byte("# Architecture\nAEGIS separates Control Plane and Execution Plane.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Hidden files and non-markdown files must be skipped.
	if err := os.WriteFile(filepath.Join(dir, ".secret.md"), []byte("# Hidden\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("plain text"), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := st.IngestDir(ctx, wsA, dir, "usr_admin", "initial import")
	if err != nil {
		t.Fatalf("IngestDir: %v", err)
	}
	if rep.Created != 2 || rep.Updated != 0 {
		t.Fatalf("first ingest = %+v, want Created=2 Updated=0", rep)
	}
	// Re-ingesting identical files must be idempotent (Unchanged=2).
	rep2, err := st.IngestDir(ctx, wsA, dir, "usr_admin", "second import")
	if err != nil {
		t.Fatalf("second IngestDir: %v", err)
	}
	if rep2.Unchanged != 2 || rep2.Created != 0 || rep2.Updated != 0 {
		t.Fatalf("second ingest = %+v, want Unchanged=2", rep2)
	}

	// Workspace isolation: wsB must see 0 pages and 0 search hits.
	treeB, err := st.Tree(ctx, wsB, "")
	if err != nil {
		t.Fatalf("Tree wsB: %v", err)
	}
	if len(treeB) != 0 {
		t.Fatalf("wsB leaked %d pages from wsA", len(treeB))
	}

	// Search in wsA finds runbooks/deploy.md with revision and sha256.
	sr, err := st.Search(ctx, wsA, "migrations", []string{"gatewayd"}, DefaultSearchBytes)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(sr.Hits) != 1 || sr.Hits[0].Path != "runbooks/deploy.md" || sr.Hits[0].Revision != 1 || sr.Hits[0].SHA256 == "" {
		t.Fatalf("unexpected search hits: %+v", sr.Hits)
	}
	cit := Citation{Path: sr.Hits[0].Path, Revision: sr.Hits[0].Revision, SHA256: sr.Hits[0].SHA256}

	// Citation is valid before page edit.
	cs, err := st.VerifyCitation(ctx, wsA, cit)
	if err != nil {
		t.Fatalf("VerifyCitation: %v", err)
	}
	if cs.Status != CitationValid {
		t.Fatalf("citation status = %+v, want valid", cs)
	}

	// Edit the page -> revision becomes 2 -> citation drift MUST be detected.
	rev2, err := st.Write(ctx, wsA, pages.Change{
		Path:    "runbooks/deploy.md",
		Base:    1,
		Content: "# Deploy Guide\nRun migrations and verify checksums before restarting gatewayd.\n",
		Author:  "usr_admin",
		Comment: "add checksum step",
	})
	if err != nil {
		t.Fatalf("Write rev2: %v", err)
	}
	if rev2.Revision != 2 {
		t.Fatalf("revision = %d, want 2", rev2.Revision)
	}

	csAfter, err := st.VerifyCitation(ctx, wsA, cit)
	if err != nil {
		t.Fatalf("VerifyCitation after edit: %v", err)
	}
	if csAfter.Status != CitationChanged || csAfter.CurrentRevision != 2 {
		t.Fatalf("expected citation changed to rev 2, got %+v", csAfter)
	}

	// Cross-workspace citation verification must return not_found.
	csCross, err := st.VerifyCitation(ctx, wsB, cit)
	if err != nil {
		t.Fatalf("VerifyCitation cross-ws: %v", err)
	}
	if csCross.Status != CitationNotFound {
		t.Fatalf("expected not_found for cross-ws citation, got %+v", csCross)
	}
}
