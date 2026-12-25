package router

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/capability"
	"github.com/gofiber/fiber/v3"
)

type downLedger struct{ audit.NoopLedger }

func (downLedger) Append(context.Context, audit.Event) (int64, error) {
	return 0, errors.New("ledger down")
}

func TestExternalDecisionWebhook(t *testing.T) {
	const secret = "decider-secret-decider-secret-32"
	cfg := &approval.RoutingConfig{Routes: []approval.Route{{WorkspaceID: "ws_a", ExternalDeciders: []approval.ExternalDecider{
		{ID: "pager", SecretEnv: "K", Actions: []string{"factory.gate"}, Decisions: []string{"approve", "deny"}},
	}}}}
	deciders, errs := cfg.Deciders(func(string) string { return secret })
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	store := newStaff2MemApprovalStore()
	for id, a := range map[string]capability.Approval{
		"apr_gate":   {WorkspaceID: "ws_a", Action: "factory.gate"},
		"apr_other":  {WorkspaceID: "ws_b", Action: "factory.gate"},
		"apr_improv": {WorkspaceID: "ws_a", Action: "factory.improvement"},
		"apr_audit":  {WorkspaceID: "ws_a", Action: "factory.gate"},
	} {
		a.ID, a.RiskClass, a.State = id, capability.RiskWriteShared, capability.ApprovalPending
		a.PrincipalID, a.ExpiresAt = "system:foreman", time.Now().Add(time.Hour)
		if err := store.Create(context.Background(), a); err != nil {
			t.Fatal(err)
		}
	}
	post := func(ledger audit.Ledger, id, decision string) int {
		app := fiber.New()
		RegisterApprovalDecisionWebhook(app, deciders, store, ledger)
		body := []byte(`{"approval_id":"` + id + `","decision":"` + decision + `","actor":"dana"}`)
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/approvals/pager", bytes.NewReader(body))
		req.Header.Set("X-AEGIS-Timestamp", ts)
		req.Header.Set("X-AEGIS-Signature", approval.SignDecision([]byte(secret), "pager", ts, body))
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	ledger := audit.NoopLedger{}
	for _, c := range []struct {
		name, id, decision string
		want               int
	}{
		{"unknown", "apr_none", "approve", http.StatusNotFound},
		{"other workspace", "apr_other", "approve", http.StatusNotFound},
		{"not listed", "apr_improv", "approve", http.StatusForbidden},
		{"approve", "apr_gate", "approve", http.StatusOK},
		{"retry", "apr_gate", "approve", http.StatusOK},
		{"opposite", "apr_gate", "deny", http.StatusConflict},
	} {
		if got := post(ledger, c.id, c.decision); got != c.want {
			t.Errorf("%s: got %d want %d", c.name, got, c.want)
		}
	}
	a, _ := store.Get(context.Background(), "apr_gate")
	if a.State != capability.ApprovalApproved || a.DecisionBy != "ext:pager" || a.DecisionReason != " (actor: dana)" {
		t.Fatalf("recorded %s by %q reason %q", a.State, a.DecisionBy, a.DecisionReason)
	}
	if got := post(downLedger{}, "apr_audit", "deny"); got != http.StatusServiceUnavailable {
		t.Fatalf("ledger down: got %d", got)
	}
	if a, _ := store.Get(context.Background(), "apr_audit"); a.State != capability.ApprovalPending {
		t.Fatalf("unaudited decision was persisted: %s", a.State)
	}
}
