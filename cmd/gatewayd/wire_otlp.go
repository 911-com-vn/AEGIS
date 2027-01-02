package main

import (
	"context"
	"log"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/metrics"
	"github.com/aegis/aegis/internal/redact"
	"github.com/jackc/pgx/v5/pgxpool"
)

// otlpAllowedLoopback returns the normalized host:port allowlist entry when
// the operator-configured AEGIS_OTLP_ENDPOINT explicitly targets a local
// loopback collector (e.g. self-hosted Arize Phoenix on 127.0.0.1:6006 or
// localhost:6006). Non-loopback private/metadata/CGNAT targets return nil so
// SSRF protection remains fail-closed.
func otlpAllowedLoopback(rawEndpoint string) []string {
	u, err := url.Parse(strings.TrimSpace(rawEndpoint))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil
	}
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return nil
	}
	isLoopbackHost := strings.EqualFold(host, "localhost")
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		host = ip.String()
		isLoopbackHost = true
	}
	if !isLoopbackHost {
		return nil
	}
	port := u.Port()
	if port == "" {
		if strings.EqualFold(u.Scheme, "https") {
			port = "443"
		} else {
			port = "80"
		}
	}
	return []string{net.JoinHostPort(strings.ToLower(host), port)}
}

// registerOTLPExporter starts a background worker that exports completed runs
// as OpenTelemetry GenAI (gen_ai.* + OpenInference) span trees to an OTLP/HTTP
// collector (such as self-hosted Arize Phoenix at http://<host>:6006/v1/traces)
// and records DF-21 delivery states in trace_deliveries (Issue #217, WS2).
func registerOTLPExporter(ctx context.Context, pgPool *pgxpool.Pool, runStore cluster.RunStore) {
	cfg := metrics.OTLPConfigFromEnv()
	if !cfg.Enabled() {
		return
	}
	if runStore == nil {
		return
	}
	client := redact.NewSSRFSafeHTTPClientWithAllowedLoopback(cfg.Timeout, otlpAllowedLoopback(cfg.Endpoint))
	exp := metrics.NewOTLPExporter(cfg, client)
	log.Printf("gatewayd: OTLP GenAI trace exporter enabled (endpoint=%s, interval=%s, service=%s)", cfg.Endpoint, cfg.BatchInterval, cfg.ServiceName)

	go func() {
		var mu sync.Mutex
		exported := make(map[string]struct{})
		// Seed with already-terminal runs on startup so we only export fresh runs.
		if recs, err := runStore.ListAll(); err == nil {
			for _, r := range recs {
				if cluster.Terminal(r.Status) {
					exported[r.RunID] = struct{}{}
				}
			}
		}

		t := time.NewTicker(cfg.BatchInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				recs, err := runStore.ListAll()
				if err != nil {
					continue
				}
				var spans []metrics.CanonicalSpan
				var batchIDs []string
				mu.Lock()
				for _, r := range recs {
					if !cluster.Terminal(r.Status) {
						continue
					}
					if _, seen := exported[r.RunID]; seen {
						continue
					}
					exported[r.RunID] = struct{}{}
					batchIDs = append(batchIDs, r.RunID)
					spans = append(spans, metrics.BuildRunSpanTree(metrics.RunTraceInput{
						RunID:         r.RunID,
						WorkspaceID:   r.WorkspaceID,
						NodeID:        r.NodeID,
						Engine:        r.Engine,
						Model:         r.Model,
						Lane:          r.Lane,
						Status:        r.Status,
						PromptPreview: r.PromptPreview,
						EndedAt:       r.UpdatedAt,
						DurationMs:    r.DurationMS,
						CostUSD:       r.CostUSD,
					})...)
				}
				mu.Unlock()
				if len(spans) == 0 {
					continue
				}
				st, expErr := exp.ExportSpans(ctx, spans)
				if expErr != nil {
					log.Printf("gatewayd: OTLP trace export (%d spans) status=%s err=%v", len(spans), st, expErr)
				}
				if pgPool != nil {
					for _, rid := range batchIDs {
						traceID := metrics.TraceIDFor(rid)
						errMsg := ""
						if expErr != nil {
							errMsg = expErr.Error()
						}
						_, _ = pgPool.Exec(ctx, `
							INSERT INTO trace_deliveries (id, trace_id, provider, payload_rev, status, attempts, last_error)
							VALUES ($1, $2, 'otlp', 1, $3, 1, $4)
							ON CONFLICT (id) DO UPDATE SET
								status = EXCLUDED.status,
								attempts = trace_deliveries.attempts + 1,
								last_error = EXCLUDED.last_error,
								updated_at = NOW()
						`, "tdel_"+rid, traceID, string(st), errMsg)
					}
				}
			}
		}
	}()
}
