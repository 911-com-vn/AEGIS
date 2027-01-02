package main

import (
	"context"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// newQuotaProbe builds a lightweight probe invoked by workitem.Service.Tick()
// every 10 minutes when an engine outage has reset_known=false.
//
// Order of checks (fail-closed):
//  1. Zero-Secrets signal: if any run for the same workspace+engine completed
//     after the latest engine_quota_reports.reported_at, the provider has
//     already recovered.
//  2. Optional direct HTTP probe when gateway has ANTHROPIC_BASE_URL and a
//     bearer/API key configured (GET /v1/models, 4s timeout, 2xx => recovered).
func newQuotaProbe(pool *pgxpool.Pool) func(ctx context.Context, workspaceID, engine string) bool {
	httpClient := &http.Client{Timeout: 4 * time.Second}
	return func(ctx context.Context, workspaceID, engine string) bool {
		if pool != nil && workspaceID != "" && engine != "" {
			var recovered bool
			err := pool.QueryRow(ctx, `
				SELECT EXISTS(
					SELECT 1 FROM run_state r
					WHERE r.workspace_id = $1
					  AND r.engine = $2
					  AND r.status = 'COMPLETED'
					  AND r.updated_at > COALESCE(
					      (SELECT max(reported_at) FROM engine_quota_reports
					       WHERE workspace_id = $1 AND engine = $2 AND out_until > NOW()),
					      NOW()
					  )
				)`, workspaceID, engine).Scan(&recovered)
			if err == nil && recovered {
				return true
			}
		}
		if strings.EqualFold(engine, "claude") {
			base := strings.TrimRight(strings.TrimSpace(os.Getenv("ANTHROPIC_BASE_URL")), "/")
			token := strings.TrimSpace(os.Getenv("ANTHROPIC_AUTH_TOKEN"))
			if token == "" {
				token = strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY"))
			}
			if base != "" && token != "" {
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/models", nil)
				if err != nil {
					return false
				}
				req.Header.Set("Authorization", "Bearer "+token)
				req.Header.Set("x-api-key", token)
				resp, err := httpClient.Do(req)
				if err != nil {
					return false
				}
				_ = resp.Body.Close()
				return resp.StatusCode >= 200 && resp.StatusCode < 300
			}
		}
		return false
	}
}
