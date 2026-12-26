package approval

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/capability"
	"github.com/jackc/pgx/v5"
)

// These tests need a real Postgres: set AEGIS_TEST_PG=postgres://... to run.
//
// The point of covering this at all is that the store it replaces was a no-op.
// A fake would have passed against it too, so the only meaningful assertion is
// against the actual table - especially the update path, which the no-op
// acknowledged and discarded.

func newTestStore(t *testing.T) (*PostgresApprovalStore, string) {
	t.Helper()
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		t.Skip("set AEGIS_TEST_PG to run")
	}
	ctx := context.Background()
	s, err := NewPostgresApprovalStore(ctx, dsn)
	if err != nil {
		t.Fatalf("NewPostgresApprovalStore: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, dsn
}

// cleanupApprovals removes the rows a test created. The table has no DELETE
// trigger any more (0008 dropped it, precisely so state could be mutated), so
// this works.
func cleanupApprovals(t *testing.T, dsn, workspace string) {
	t.Helper()
	ctx := context.Background()
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("pgx.Connect: %v", err)
	}
	defer func() { _ = db.Close(ctx) }()
	if _, err := db.Exec(ctx, "DELETE FROM approvals WHERE workspace_id = $1", workspace); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
}

func sampleApproval(id, ws string) capability.Approval {
	return capability.Approval{
		ID:          id,
		TaskID:      "tsk_pg_test",
		RunID:       "run_pg_test",
		PrincipalID: "agt_pg_test",
		WorkspaceID: ws,
		Action:      "approval.create",
		RiskClass:   capability.RiskWriteShared,
		Payload:     map[string]any{"command": "rm -rf build", "risk": "high"},
		State:       capability.ApprovalPending,
		ExpiresAt:   time.Now().Add(time.Hour),
	}
}

func TestPostgresApprovalStoreCreateGetRoundTrip(t *testing.T) {
	s, dsn := newTestStore(t)
	const ws = "ws_pg_store_rt"
	cleanupApprovals(t, dsn, ws)
	defer cleanupApprovals(t, dsn, ws)
	ctx := context.Background()

	in := sampleApproval("apr_pg_rt_1", ws)
	if err := s.Create(ctx, in); err != nil {
		t.Fatalf("Create: %v", err)
	}
	got, err := s.Get(ctx, in.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.ID != in.ID || got.TaskID != in.TaskID || got.RunID != in.RunID {
		t.Fatalf("identity fields did not survive: %+v", got)
	}
	if got.PrincipalID != in.PrincipalID || got.WorkspaceID != in.WorkspaceID || got.Action != in.Action {
		t.Fatalf("attribution fields did not survive: %+v", got)
	}
	if got.RiskClass != capability.RiskWriteShared {
		t.Fatalf("risk_class = %q", got.RiskClass)
	}
	if got.State != capability.ApprovalPending {
		t.Fatalf("state = %q", got.State)
	}
	if got.Payload["command"] != "rm -rf build" {
		t.Fatalf("payload did not round-trip through JSONB: %+v", got.Payload)
	}
	if got.CreatedAt.IsZero() {
		t.Fatal("created_at was not defaulted")
	}
}

func TestPostgresApprovalStoreGetMissing(t *testing.T) {
	s, _ := newTestStore(t)
	_, err := s.Get(context.Background(), "apr_pg_does_not_exist")
	if !errors.Is(err, ErrApprovalNotFound) {
		t.Fatalf("want ErrApprovalNotFound, got %v", err)
	}
}

// TestPostgresApprovalStoreUpdatePersistsDecision is the regression test for
// the whole reason this store exists. With the no-op adapter, Approve/Deny
// mutated an in-memory copy, Update returned nil, and the decision vanished.
func TestPostgresApprovalStoreUpdatePersistsDecision(t *testing.T) {
	s, dsn := newTestStore(t)
	const ws = "ws_pg_store_update"
	cleanupApprovals(t, dsn, ws)
	defer cleanupApprovals(t, dsn, ws)
	ctx := context.Background()

	a := sampleApproval("apr_pg_upd_1", ws)
	if err := s.Create(ctx, a); err != nil {
		t.Fatalf("Create: %v", err)
	}
	decidedAt := time.Now().UTC().Truncate(time.Millisecond)
	if err := a.Approve("hum_pg_test", "looks fine", ctx); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	a.DecisionAt = decidedAt
	if err := s.Update(ctx, a); err != nil {
		t.Fatalf("Update: %v", err)
	}

	// Re-read through a SEPARATE query: the decision must be in the table,
	// not merely in the struct we just handed over.
	got, err := s.Get(ctx, a.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.State != capability.ApprovalApproved {
		t.Fatalf("state did not persist: %q", got.State)
	}
	if got.DecisionBy != "hum_pg_test" {
		t.Fatalf("decision_by did not persist: %q", got.DecisionBy)
	}
	if got.DecisionReason != "looks fine" {
		t.Fatalf("decision_reason did not persist: %q", got.DecisionReason)
	}
	if got.DecisionAt.IsZero() {
		t.Fatal("decision_at did not persist")
	}
}

func TestPostgresApprovalStoreUpdateMissingIsAnError(t *testing.T) {
	s, _ := newTestStore(t)
	a := sampleApproval("apr_pg_upd_missing", "ws_pg_store_missing")
	a.State = capability.ApprovalDenied
	err := s.Update(context.Background(), a)
	if !errors.Is(err, ErrApprovalNotFound) {
		t.Fatalf("a decision against a nonexistent approval must error, got %v", err)
	}
}

func TestPostgresApprovalStoreListFilters(t *testing.T) {
	s, dsn := newTestStore(t)
	const ws = "ws_pg_store_list"
	cleanupApprovals(t, dsn, ws)
	defer cleanupApprovals(t, dsn, ws)
	ctx := context.Background()

	pending := sampleApproval("apr_pg_list_p", ws)
	approved := sampleApproval("apr_pg_list_a", ws)
	if err := s.Create(ctx, pending); err != nil {
		t.Fatalf("Create pending: %v", err)
	}
	if err := s.Create(ctx, approved); err != nil {
		t.Fatalf("Create approved: %v", err)
	}
	approved.State = capability.ApprovalApproved
	if err := s.Update(ctx, approved); err != nil {
		t.Fatalf("Update: %v", err)
	}

	all, err := s.List(ctx, "", ws)
	if err != nil {
		t.Fatalf("List all: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("List all = %d rows, want 2", len(all))
	}

	onlyPending, err := s.List(ctx, capability.ApprovalPending, ws)
	if err != nil {
		t.Fatalf("List pending: %v", err)
	}
	if len(onlyPending) != 1 || onlyPending[0].ID != pending.ID {
		t.Fatalf("List pending = %+v, want only %s", onlyPending, pending.ID)
	}

	otherWS, err := s.List(ctx, "", "ws_pg_store_list_other")
	if err != nil {
		t.Fatalf("List other ws: %v", err)
	}
	if len(otherWS) != 0 {
		t.Fatalf("workspace filter leaked %d rows", len(otherWS))
	}
}

func TestPostgresApprovalStorePendingIDs(t *testing.T) {
	s, dsn := newTestStore(t)
	const ws = "ws_pg_store_pending"
	cleanupApprovals(t, dsn, ws)
	defer cleanupApprovals(t, dsn, ws)
	ctx := context.Background()

	ids, err := s.PendingIDs(ctx)
	if err != nil {
		t.Fatalf("PendingIDs on empty: %v", err)
	}
	before := len(ids)

	three := []string{"apr_pg_pend_1", "apr_pg_pend_2", "apr_pg_pend_3"}
	for _, id := range three {
		if err := s.Create(ctx, sampleApproval(id, ws)); err != nil {
			t.Fatalf("Create %s: %v", id, err)
		}
		time.Sleep(2 * time.Millisecond) // ordering is by created_at
	}
	// Deny the middle one; it must drop out of the pending scan.
	middle := sampleApproval(three[1], ws)
	middle.State = capability.ApprovalDenied
	if err := s.Update(ctx, middle); err != nil {
		t.Fatalf("Update: %v", err)
	}

	ids, err = s.PendingIDs(ctx)
	if err != nil {
		t.Fatalf("PendingIDs: %v", err)
	}
	if len(ids) != before+2 {
		t.Fatalf("PendingIDs = %d, want %d", len(ids), before+2)
	}
	for _, id := range ids {
		if id == three[1] {
			t.Fatalf("denied approval %s is still pending", id)
		}
	}
}

func TestPostgresApprovalStoreRejectsAnUnexpiringApproval(t *testing.T) {
	s, dsn := newTestStore(t)
	const ws = "ws_pg_store_noexp"
	cleanupApprovals(t, dsn, ws)
	defer cleanupApprovals(t, dsn, ws)
	a := sampleApproval("apr_pg_noexp", ws)
	a.ExpiresAt = time.Time{}
	err := s.Create(context.Background(), a)
	if err == nil {
		t.Fatal("an approval with no expiry is a standing grant and must be refused")
	}
}

// TestPostgresApprovalStoreReadRiskIsUnrepresentable documents a deliberate
// asymmetry: the table CHECK allows only write.local, write.shared and
// destructive. A "read" approval is meaningless - reading needs no human - so
// the database rejects it rather than storing a row nothing will act on.
func TestPostgresApprovalStoreReadRiskIsUnrepresentable(t *testing.T) {
	s, dsn := newTestStore(t)
	const ws = "ws_pg_store_read"
	cleanupApprovals(t, dsn, ws)
	defer cleanupApprovals(t, dsn, ws)
	a := sampleApproval("apr_pg_read", ws)
	a.RiskClass = capability.RiskRead
	if err := s.Create(context.Background(), a); err == nil {
		t.Fatal("risk_class=read must violate the table CHECK")
	}
}

// Of many concurrent callers exactly one gets to use an approval, and only once
// it is approved and before it expires.
func TestPostgresApprovalStoreConsumeOnce(t *testing.T) {
	s, dsn := newTestStore(t)
	const ws = "ws_pg_store_consume"
	cleanupApprovals(t, dsn, ws)
	defer cleanupApprovals(t, dsn, ws)
	ctx := t.Context()

	a := sampleApproval("apr_pg_consume", ws)
	if err := s.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := s.Consume(ctx, a.ID); !errors.Is(err, ErrApprovalConflict) {
		t.Fatalf("pending: %v want conflict", err)
	}
	if err := a.Approve("usr_boss", "", ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(ctx, a); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 10)
	for range cap(results) {
		go func() { results <- s.Consume(ctx, a.ID) }()
	}
	won := 0
	for range cap(results) {
		if err := <-results; err == nil {
			won++
		} else if !errors.Is(err, ErrApprovalConflict) {
			t.Errorf("consume: %v", err)
		}
	}
	if won != 1 {
		t.Errorf("%d callers used the approval, want 1", won)
	}

	late := sampleApproval("apr_pg_consume_late", ws)
	late.State, late.ExpiresAt = capability.ApprovalApproved, time.Now().Add(-time.Minute)
	if err := s.Create(ctx, late); err != nil {
		t.Fatal(err)
	}
	if err := s.Consume(ctx, late.ID); !errors.Is(err, ErrApprovalConflict) {
		t.Errorf("expired: %v want conflict", err)
	}
}
