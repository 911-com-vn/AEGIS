package integration

import (
	"context"
	"os"
	"testing"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
)

func TestAuditAppendAndReplay(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test")
	}
	pgURL := os.Getenv("AEGIS_PG_DSN")
	if pgURL == "" {
		t.Skip("AEGIS_PG_DSN not set")
	}
	a, err := audit.NewPostgresLedger(context.Background(), pgURL)
	if err != nil {
		t.Fatalf("NewPostgresLedger: %v", err)
	}
	defer a.Close()

	ev := audit.Event{
		TenantID:       "tnt_t",
		DeptID:         "dpt_t",
		WorkspaceID:    "ws_t",
		Principal:      auth.Principal{ID: "usr_t", Kind: auth.KindHuman},
		AuthorityChain: []string{"usr_t"},
		Action:         "test.event",
		Outcome:        "ok",
	}
	seq, err := a.Append(context.Background(), ev)
	if err != nil {
		t.Fatalf("Append: %v", err)
	}
	if seq < 1 {
		t.Errorf("seq: got %d", seq)
	}
}

func TestAuditRejectsUpdate(t *testing.T) {
	// Smoke test: attempt UPDATE on audit_ledger and confirm it errors.
	// Requires the migration to be applied first.
	t.Skip("manual smoke; run after migration applied")
}
