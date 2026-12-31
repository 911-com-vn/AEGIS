package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/redact"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
)

const (
	anomalyWebhookInterval = 60 * time.Second
	anomalyDedupTTL        = 15 * time.Minute
)

// registerAnomalySurface wires GET /api/v1/system/anomalies and an optional
// SSRF-safe outbound webhook digest (AEGIS_ANOMALY_WEBHOOK_URL) with 15m dedup.
func registerAnomalySurface(
	ctx context.Context,
	api fiber.Router,
	reg *cluster.Registry,
	sp *selfProtection,
	autoStore automation.AutomationStore,
	runStore cluster.RunStore,
) {
	eval := func(c context.Context) cluster.AnomalyReport {
		now := time.Now().UTC()
		in := cluster.AnomalyInputs{}
		if sp != nil && sp.quotaBreaker != nil {
			in.QuotaBreakers = sp.quotaBreaker.Snapshot(c, now)
		}
		if sp != nil && sp.burnRate != nil {
			for _, b := range sp.burnRate.HighUtilization(c, 0.80, now) {
				in.BurnRates = append(in.BurnRates, cluster.BurnRateSummary{
					Scope:       b.Scope,
					WorkspaceID: b.WorkspaceID,
					CurrentRuns: b.CurrentRuns,
					LimitRuns:   b.LimitRuns,
					Utilization: b.Utilization,
				})
			}
		}
		if ss, ok := autoStore.(automation.SafetyStore); ok && ss != nil {
			if paused, err := ss.ListAutoPaused(c); err == nil {
				for _, a := range paused {
					in.AutoPaused = append(in.AutoPaused, cluster.AutoPausedAutomationSummary{
						ID:                  a.ID,
						WorkspaceID:         a.WorkspaceID,
						ConsecutiveFailures: a.ConsecutiveFailures,
						Reason:              a.AutoPausedReason,
						PausedAt:            a.AutoPausedAt,
					})
				}
			}
		}
		if reg != nil {
			in.Nodes = reg.Online()
			in.ReapedContainerCount = func(n cluster.NodeStatus) int64 { return n.ReapedContainersTotal }
		}
		if runStore != nil {
			if recs, err := runStore.ListAll(); err == nil {
				cutoff := now.Add(-time.Hour)
				for _, r := range recs {
					if r.Status == cluster.RunOrphaned && !r.UpdatedAt.Before(cutoff) {
						in.RecentOrphanedRuns++
					}
				}
			}
		}
		return cluster.EvaluateAnomalies(in, now)
	}

	router.RegisterAnomalyRoutes(api, eval)

	webhookURL := strings.TrimSpace(os.Getenv("AEGIS_ANOMALY_WEBHOOK_URL"))
	if webhookURL == "" {
		return
	}
	client := redact.NewSSRFSafeHTTPClientWithAllowedLoopback(10*time.Second, nil)
	go runAnomalyWebhookLoop(ctx, webhookURL, client, eval)
}

func runAnomalyWebhookLoop(ctx context.Context, webhookURL string, client *http.Client, eval func(context.Context) cluster.AnomalyReport) {
	var mu sync.Mutex
	lastSent := map[string]time.Time{}

	t := time.NewTicker(anomalyWebhookInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			evalCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			rep := eval(evalCtx)
			cancel()
			if rep.Count == 0 {
				continue
			}
			now := time.Now().UTC()
			var fresh []cluster.AnomalyItem
			mu.Lock()
			for _, it := range rep.Items {
				sig := it.Kind + "|" + it.Severity + "|" + it.Title
				if prev, ok := lastSent[sig]; ok && now.Sub(prev) < anomalyDedupTTL {
					continue
				}
				lastSent[sig] = now
				fresh = append(fresh, it)
			}
			mu.Unlock()
			if len(fresh) == 0 {
				continue
			}
			payload, err := json.Marshal(map[string]any{
				"source":       "aegis.anomalies",
				"severity":     rep.Severity,
				"count":        len(fresh),
				"items":        fresh,
				"evaluated_at": rep.EvaluatedAt,
			})
			if err != nil {
				continue
			}
			reqCtx, rcancel := context.WithTimeout(ctx, 10*time.Second)
			req, rerr := http.NewRequestWithContext(reqCtx, http.MethodPost, webhookURL, bytes.NewReader(payload))
			if rerr == nil {
				req.Header.Set("Content-Type", "application/json")
				if resp, derr := client.Do(req); derr != nil {
					log.Printf("gatewayd: anomaly webhook delivery failed: %v", derr)
				} else {
					_ = resp.Body.Close()
				}
			}
			rcancel()
		}
	}
}
