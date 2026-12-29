package opsrunner

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type stubProvider struct {
	spec         ContextProviderSpec
	allowedUsers map[string]bool
	delay        time.Duration
	rows         []map[string]any
}

func (s *stubProvider) Spec() ContextProviderSpec { return s.spec }
func (s *stubProvider) Authorize(_ context.Context, _ string, principalID string) error {
	if !s.allowedUsers[principalID] {
		return errors.New("not in department")
	}
	return nil
}
func (s *stubProvider) Query(ctx context.Context, req QueryRequest) (QueryAnswer, error) {
	if s.delay > 0 {
		select {
		case <-time.After(s.delay):
		case <-ctx.Done():
			return QueryAnswer{}, ctx.Err()
		}
	}
	return QueryAnswer{Summary: "ok:" + req.Question, Rows: s.rows}, nil
}

type captureAudit struct {
	entries []string
}

func (a *captureAudit) Record(_ context.Context, ws, runID, principalID, action, outcome, detail string) error {
	a.entries = append(a.entries, strings.Join([]string{ws, principalID, action, outcome, detail}, "|"))
	return nil
}

func TestContextProviderEnforcesAuthzTimeoutAndAudit(t *testing.T) {
	aud := &captureAudit{}
	reg := NewProviderRegistry(aud)

	_ = reg.Register(&stubProvider{
		spec: ContextProviderSpec{
			ID:           "erp_invoices",
			Name:         "ERP Invoices (Read-Only)",
			Mode:         ContextModeAgent,
			Read:         true,
			Write:        false,
			QueryTimeout: 50 * time.Millisecond,
		},
		allowedUsers: map[string]bool{"usr_finance": true},
		rows:         []map[string]any{{"invoice_id": "INV-100", "amount_usd": 420.5}},
	})
	_ = reg.Register(&stubProvider{
		spec: ContextProviderSpec{
			ID:           "slow_warehouse",
			Name:         "Slow Warehouse",
			Mode:         ContextModeAgent,
			Read:         true,
			Write:        false,
			QueryTimeout: 30 * time.Millisecond,
		},
		allowedUsers: map[string]bool{"usr_finance": true},
		delay:        500 * time.Millisecond,
	})

	// Unauthorized user sees no data and gets audited denial.
	if _, err := reg.Query(context.Background(), "erp_invoices", QueryRequest{
		WorkspaceID: "ws_1", PrincipalID: "usr_intern", RunID: "run_1", Question: "list invoices",
	}); !errors.Is(err, ErrContextUnauthorized) {
		t.Fatalf("expected ErrContextUnauthorized, got %v", err)
	}

	// Authorized user receives read-only rows and audit entry is recorded.
	ans, err := reg.Query(context.Background(), "erp_invoices", QueryRequest{
		WorkspaceID: "ws_1", PrincipalID: "usr_finance", RunID: "run_2", Question: "list invoices",
	})
	if err != nil || len(ans.Rows) != 1 || ans.Rows[0]["invoice_id"] != "INV-100" {
		t.Fatalf("authorized query failed: ans=%+v err=%v", ans, err)
	}

	// Hanging data source times out cleanly without stalling the run.
	start := time.Now()
	if _, err := reg.Query(context.Background(), "slow_warehouse", QueryRequest{
		WorkspaceID: "ws_1", PrincipalID: "usr_finance", RunID: "run_3", Question: "heavy join",
	}); !errors.Is(err, ErrContextTimeout) {
		t.Fatalf("expected ErrContextTimeout, got %v", err)
	}
	if time.Since(start) > 250*time.Millisecond {
		t.Fatalf("timeout took too long: %s", time.Since(start))
	}

	// Every read attempt (denied, ok, timeout) has an audit entry.
	if len(aud.entries) != 3 {
		t.Fatalf("expected 3 audit entries, got %d: %v", len(aud.entries), aud.entries)
	}
}
