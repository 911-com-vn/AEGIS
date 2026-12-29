package main

import (
	"context"
	"log"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	gateway "github.com/aegis/aegis/cmd/gateway"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/opsrunner"
	"github.com/aegis/aegis/internal/router"
)

type ledgerOpsAudit struct {
	ledger audit.Ledger
}

func (l ledgerOpsAudit) Record(ctx context.Context, workspaceID, runID, principalID, action, outcome, detail string) error {
	if l.ledger == nil {
		return nil
	}
	_, err := l.ledger.Append(ctx, audit.Event{
		OccurredAt:  time.Now().UTC(),
		WorkspaceID: workspaceID,
		TaskID:      "opsrunner",
		PrincipalID: principalID,
		RunID:       runID,
		Action:      action,
		Outcome:     outcome,
		Command:     detail,
	})
	if err != nil {
		log.Printf("gatewayd: opsrunner audit: %v", err)
	}
	return err
}

// registerOpsProviders mounts AG-23 business ContextProviders (starting with
// the Finance / Accounting read-only Postgres adapter over F21 ws_tables &
// ws_records) onto gatewayd REST and MCP routes.
func registerOpsProviders(app *gateway.App, pool *pgxpool.Pool, ledger audit.Ledger) {
	if app == nil || pool == nil {
		return
	}
	var allowed []string
	if raw := strings.TrimSpace(os.Getenv("AEGIS_FINANCE_ALLOWED_PRINCIPALS")); raw != "" {
		for _, p := range strings.Split(raw, ",") {
			if p = strings.TrimSpace(p); p != "" {
				allowed = append(allowed, p)
			}
		}
	}
	reg := opsrunner.NewProviderRegistry(ledgerOpsAudit{ledger: ledger})
	if err := reg.Register(opsrunner.NewFinanceWorkspaceProvider(pool, allowed)); err != nil {
		log.Printf("gatewayd: register finance_records provider: %v", err)
		return
	}
	deps := router.OpsRunnerDeps{Registry: reg}
	router.RegisterOpsRunnerRoutes(app.API, deps)
	router.RegisterOpsRunnerMCPTools(app.MCPRegistry, deps)
}
