// Command opsrunner runs Profile A (Business Ops) structured plans with
// read-only business ContextProviders, approval gates, and audit logging (AG-23).
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aegis/aegis/internal/opsrunner"
)

type stderrAuditLogger struct{}

func (stderrAuditLogger) Record(_ context.Context, workspaceID, runID, principalID, action, outcome, detail string) error {
	rec := map[string]any{
		"ts":           time.Now().UTC().Format(time.RFC3339),
		"workspace_id": workspaceID,
		"run_id":       runID,
		"principal_id": principalID,
		"action":       action,
		"outcome":      outcome,
		"detail":       detail,
	}
	b, _ := json.Marshal(rec)
	fmt.Fprintf(os.Stderr, "audit: %s\n", b)
	return nil
}

func splitCSV(raw string) []string {
	var out []string
	for _, s := range strings.Split(raw, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func main() {
	planPath := flag.String("plan", "", "Path to Profile A JSON plan file")
	dsn := flag.String("dsn", os.Getenv("AEGIS_PG_DSN"), "Postgres DSN for live business ContextProviders (defaults to AEGIS_PG_DSN)")
	allowed := flag.String("allowed-principals", os.Getenv("AEGIS_FINANCE_ALLOWED_PRINCIPALS"), "Comma-separated principal IDs allowed to query finance_records")
	listProviders := flag.Bool("list-providers", false, "Print configured ContextProvider specs as JSON and exit")
	flag.Parse()

	ctx := context.Background()
	auditLog := stderrAuditLogger{}
	var reg *opsrunner.ProviderRegistry
	var pool *pgxpool.Pool
	if strings.TrimSpace(*dsn) != "" {
		var err error
		pool, err = pgxpool.New(ctx, *dsn)
		if err != nil {
			fmt.Fprintf(os.Stderr, "opsrunner: connect postgres: %v\n", err)
			os.Exit(1)
		}
		defer pool.Close()
		reg = opsrunner.NewProviderRegistry(auditLog)
		if err := reg.Register(opsrunner.NewFinanceWorkspaceProvider(pool, splitCSV(*allowed))); err != nil {
			fmt.Fprintf(os.Stderr, "opsrunner: register finance_records: %v\n", err)
			os.Exit(1)
		}
	}

	if *listProviders {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if reg == nil {
			_ = enc.Encode([]opsrunner.ContextProviderSpec{})
			return
		}
		_ = enc.Encode(reg.Specs())
		return
	}

	if *planPath == "" {
		fmt.Fprintln(os.Stderr, "usage: opsrunner --plan <plan.json> [--dsn <postgres_dsn>]")
		os.Exit(2)
	}
	raw, err := os.ReadFile(*planPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "opsrunner: read plan: %v\n", err)
		os.Exit(1)
	}
	var plan opsrunner.Plan
	if err := json.Unmarshal(raw, &plan); err != nil {
		fmt.Fprintf(os.Stderr, "opsrunner: parse plan: %v\n", err)
		os.Exit(1)
	}
	runner := &opsrunner.Runner{
		Providers: reg,
		Audit:     auditLog,
	}
	results, err := runner.Execute(ctx, plan)
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(results)
	if err != nil {
		fmt.Fprintf(os.Stderr, "opsrunner: %v\n", err)
		os.Exit(1)
	}
}
