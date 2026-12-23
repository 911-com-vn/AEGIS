package approval

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/capability"
	"github.com/jackc/pgx/v5"
)

// F20-F3 regression tests: the pending-only CAS update and the in-transaction
// hook rollback in PostgresApprovalStore. They need a real Postgres because the
// guarantee lives in the WHERE clause; a fake store would not prove it.

func f20HighApprovalDSN(t *testing.T) string {
	t.Helper()
	if dsn := strings.TrimSpace(os.Getenv("AEGIS_TEST_PG")); dsn != "" {
		return dsn
	}
	if dsn := strings.TrimSpace(os.Getenv("AEGIS_PG_DSN")); dsn != "" {
		return dsn
	}
	t.Skip("no PostgreSQL; set AEGIS_TEST_PG or AEGIS_PG_DSN for the F20-F3 CAS check")
	return ""
}

func f20HighApprovalStore(t *testing.T) (*PostgresApprovalStore, string) {
	t.Helper()
	dsn := f20HighApprovalDSN(t)
	ctx := context.Background()
	s, err := NewPostgresApprovalStore(ctx, dsn)
	if err != nil {
		t.Fatalf("NewPostgresApprovalStore: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, dsn
}

func f20HighCleanupApprovals(t *testing.T, dsn, ws string) {
	t.Helper()
	ctx := context.Background()
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("pgx.Connect: %v", err)
	}
	defer func() { _ = db.Close(ctx) }()
	if _, err := db.Exec(ctx, "DELETE FROM approvals WHERE workspace_id = $1", ws); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
}

func f20HighApproval(id, ws string) capability.Approval {
	return capability.Approval{
		ID:          id,
		TaskID:      "imp:imp_f20_cas",
		RunID:       "run_f20_cas",
		PrincipalID: "usr_f20_author",
		WorkspaceID: ws,
		Action:      "factory.improvement",
		RiskClass:   capability.RiskWriteShared,
		Payload:     map[string]any{"proposal_id": "imp_f20_cas", "factory_id": "fac_f20"},
		State:       capability.ApprovalPending,
		ExpiresAt:   time.Now().Add(time.Hour),
	}
}

func TestF20HighApprovalCASPendingOnly(t *testing.T) {
	s, dsn := f20HighApprovalStore(t)
	const ws = "ws_f20_cas_pending"
	f20HighCleanupApprovals(t, dsn, ws)
	defer f20HighCleanupApprovals(t, dsn, ws)
	ctx := context.Background()

	a := f20HighApproval("apr_f20_cas_1", ws)
	if err := s.Create(ctx, a); err != nil {
		t.Fatalf("Create: %v", err)
	}
	approved := a
	approved.State = capability.ApprovalApproved
	approved.DecisionBy = "usr_f20_reviewer"
	approved.DecisionAt = time.Now().UTC()
	approved.DecisionReason = "ok"
	hookRan := false
	if err := s.UpdateWithHook(ctx, approved, func(context.Context) error {
		hookRan = true
		return nil
	}); err != nil {
		t.Fatalf("UpdateWithHook pending->approved: %v", err)
	}
	if !hookRan {
		t.Fatal("decision hook did not run inside the CAS update")
	}
	got, err := s.Get(ctx, a.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.State != capability.ApprovalApproved || got.DecisionBy != "usr_f20_reviewer" {
		t.Fatalf("approved decision did not persist: %+v", got)
	}

	// A second decision cannot overwrite an already decided approval.
	denied := a
	denied.State = capability.ApprovalDenied
	denied.DecisionBy = "usr_f20_other"
	denied.DecisionAt = time.Now().UTC()
	hookRan = false
	if err := s.UpdateWithHook(ctx, denied, func(context.Context) error {
		hookRan = true
		return nil
	}); !errors.Is(err, ErrApprovalConflict) {
		t.Fatalf("second decision error = %v, want ErrApprovalConflict", err)
	}
	if hookRan {
		t.Fatal("hook ran though the CAS update matched no pending row")
	}
	got, _ = s.Get(ctx, a.ID)
	if got.State != capability.ApprovalApproved || got.DecisionBy != "usr_f20_reviewer" {
		t.Fatalf("conflicting decision mutated the row: %+v", got)
	}
}

func TestF20HighApprovalHookRollbackAndExpiredConflict(t *testing.T) {
	s, dsn := f20HighApprovalStore(t)
	const ws = "ws_f20_cas_rollback"
	f20HighCleanupApprovals(t, dsn, ws)
	defer f20HighCleanupApprovals(t, dsn, ws)
	ctx := context.Background()

	a := f20HighApproval("apr_f20_cas_2", ws)
	if err := s.Create(ctx, a); err != nil {
		t.Fatalf("Create: %v", err)
	}
	approved := a
	approved.State = capability.ApprovalApproved
	approved.DecisionBy = "usr_f20_reviewer"
	approved.DecisionAt = time.Now().UTC()
	boom := errors.New("hook boom")
	if err := s.UpdateWithHook(ctx, approved, func(context.Context) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("hook error = %v, want boom", err)
	}
	got, err := s.Get(ctx, a.ID)
	if err != nil {
		t.Fatalf("Get after rollback: %v", err)
	}
	if got.State != capability.ApprovalPending || got.DecisionBy != "" {
		t.Fatalf("hook failure did not roll back the approval: %+v", got)
	}

	// An expired pending approval must not be approvable (WHERE expires_at > now()).
	expired := f20HighApproval("apr_f20_cas_exp", ws)
	if err := s.Create(ctx, expired); err != nil {
		t.Fatalf("Create expired: %v", err)
	}
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("pgx.Connect: %v", err)
	}
	if _, err := db.Exec(ctx, "UPDATE approvals SET expires_at = now() - interval '1 minute' WHERE approval_id = $1", expired.ID); err != nil {
		_ = db.Close(ctx)
		t.Fatalf("age approval: %v", err)
	}
	_ = db.Close(ctx)

	approveExpired := expired
	approveExpired.State = capability.ApprovalApproved
	approveExpired.DecisionBy = "usr_f20_reviewer"
	approveExpired.DecisionAt = time.Now().UTC()
	if err := s.UpdateWithHook(ctx, approveExpired, func(context.Context) error { return nil }); !errors.Is(err, ErrApprovalConflict) {
		t.Fatalf("expired approval update error = %v, want ErrApprovalConflict", err)
	}
	gotExpired, err := s.Get(ctx, expired.ID)
	if err != nil {
		t.Fatalf("Get expired: %v", err)
	}
	if gotExpired.State != capability.ApprovalPending {
		t.Fatalf("expired approval was persisted as %q", gotExpired.State)
	}

	missing := f20HighApproval("apr_f20_cas_missing", ws)
	missing.State = capability.ApprovalDenied
	if err := s.UpdateWithHook(ctx, missing, func(context.Context) error { return nil }); !errors.Is(err, ErrApprovalNotFound) {
		t.Fatalf("missing approval update error = %v, want ErrApprovalNotFound", err)
	}
}
