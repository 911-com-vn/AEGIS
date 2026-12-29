package agentfs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/pages"
)

func TestResolveNamespaceFailClosedAndBlocksCrossUserRequest(t *testing.T) {
	alice := auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{"ws_1"}}

	// Resolves strictly from verified framework identity.
	rs, err := ResolveNamespace("user/{user_id}", Identity{Principal: alice, Workspace: "ws_1"}, "", AccessOptions{})
	if err != nil || rs.Space.Owner != "user/usr_alice" {
		t.Fatalf("ResolveNamespace alice = %+v err=%v", rs, err)
	}

	// Agent attempting to request another user's namespace via argument MUST be rejected.
	if _, err := ResolveNamespace("user/{user_id}", Identity{Principal: alice, Workspace: "ws_1"}, "user/usr_bob", AccessOptions{}); !errors.Is(err, ErrNamespaceForbidden) {
		t.Fatalf("cross-user namespace request must fail with ErrNamespaceForbidden, got %v", err)
	}

	// Missing identity fails closed.
	if _, err := ResolveNamespace("workitem/{work_item_id}", Identity{Principal: alice, Workspace: "ws_1"}, "", AccessOptions{}); !errors.Is(err, ErrIdentityRequired) {
		t.Fatalf("missing work_item_id must fail closed with ErrIdentityRequired, got %v", err)
	}

	// Cross-workspace access fails closed.
	if _, err := ResolveNamespace("shared", Identity{Principal: alice, Workspace: "ws_other"}, "", AccessOptions{}); !errors.Is(err, ErrNamespaceForbidden) {
		t.Fatalf("cross-workspace must fail with ErrNamespaceForbidden, got %v", err)
	}
}

func TestAgentFSQuotasHandoffAndReplaceLinesPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("AEGIS_TEST_PG"))
	if dsn == "" {
		t.Skip("AEGIS_TEST_PG not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect test pg: %v", err)
	}
	defer pool.Close()

	ws := fmt.Sprintf("ws_ag09_%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM page_revisions WHERE page_id IN (SELECT p.id FROM pages p JOIN page_spaces s ON s.id = p.space_id WHERE s.workspace_id = $1)`, ws)
		_, _ = pool.Exec(ctx, `DELETE FROM pages WHERE space_id IN (SELECT id FROM page_spaces WHERE workspace_id = $1)`, ws)
		_, _ = pool.Exec(ctx, `DELETE FROM page_spaces WHERE workspace_id = $1`, ws)
	})

	st := New(pool)
	agent := auth.Principal{ID: "agt_worker", Kind: auth.KindAgent, Workspaces: []string{ws}}
	rs, err := ResolveNamespace("workitem/{work_item_id}", Identity{Principal: agent, Workspace: ws, WorkItemID: "wi_42"}, "", AccessOptions{
		MaxFileBytes:      200,
		MaxNamespaceBytes: 300,
	})
	if err != nil {
		t.Fatalf("ResolveNamespace: %v", err)
	}

	// Write handoff.md from stage 1.
	rev1, err := st.Write(ctx, rs, pages.Change{
		Path:    "handoff.md",
		Base:    0,
		Content: "# Handoff\nStatus: draft\nNext: run integration tests\n",
		Author:  agent.ID,
		Comment: "stage 1 output",
	})
	if err != nil || rev1.Revision != 1 {
		t.Fatalf("Write rev1: rev=%+v err=%v", rev1, err)
	}

	// Replace line 2 in place.
	rev2, err := st.ReplaceLines(ctx, rs, "handoff.md", 1, 2, 2, "Status: verified", agent.ID, "stage 2 update")
	if err != nil || rev2.Revision != 2 || !strings.Contains(rev2.Content, "Status: verified") {
		t.Fatalf("ReplaceLines: rev=%+v err=%v", rev2, err)
	}

	// Search finds updated content.
	hits, err := st.Search(ctx, rs, "verified")
	if err != nil || len(hits) != 1 || hits[0].LineNumber != 2 {
		t.Fatalf("Search hits = %+v err=%v", hits, err)
	}

	// Per-file quota blocks oversized write.
	if _, err := st.Write(ctx, rs, pages.Change{
		Path:    "big.md",
		Base:    0,
		Content: strings.Repeat("a", 250),
		Author:  agent.ID,
	}); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("expected per-file ErrQuotaExceeded, got %v", err)
	}

	// Per-namespace quota blocks cumulative overflow.
	if _, err := st.Write(ctx, rs, pages.Change{
		Path:    "second.md",
		Base:    0,
		Content: strings.Repeat("b", 180),
		Author:  agent.ID,
	}); err != nil {
		t.Fatalf("second.md write failed: %v", err)
	}
	if _, err := st.Write(ctx, rs, pages.Change{
		Path:    "third.md",
		Base:    0,
		Content: strings.Repeat("c", 150),
		Author:  agent.ID,
	}); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("expected namespace ErrQuotaExceeded, got %v", err)
	}
}
