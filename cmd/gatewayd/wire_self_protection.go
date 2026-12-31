package main

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/metrics"
	"github.com/aegis/aegis/internal/queue"
	"github.com/redis/go-redis/v9"
)

// selfProtection bundles the fleet-wide Provider 429 Quota Circuit Breaker and
// rolling 1-hour Burn-Rate Guard (WS3).
type selfProtection struct {
	rdb          *redis.Client
	quotaBreaker *cluster.QuotaBreaker
	burnRate     *budget.BurnRateGuard
}

func newSelfProtection(redisAddr string) *selfProtection {
	var rdb *redis.Client
	if strings.TrimSpace(redisAddr) != "" {
		rdb = redis.NewClient(&redis.Options{Addr: redisAddr})
	}
	return &selfProtection{
		rdb:          rdb,
		quotaBreaker: cluster.NewQuotaBreaker(rdb, cluster.QuotaBreakerConfigFromEnv()),
		burnRate:     budget.NewBurnRateGuard(rdb, budget.BurnRateConfigFromEnv()),
	}
}

func (p *selfProtection) close() {
	if p != nil && p.rdb != nil {
		_ = p.rdb.Close()
	}
}

// observe wraps the RunObserver chain to feed 429/quota outcomes into the
// QuotaBreaker and run costs into the BurnRateGuard.
func (p *selfProtection) observe(next budget.RunObserver) budget.RunObserver {
	if p == nil {
		return next
	}
	return &selfProtectionObserver{next: next, sp: p}
}

type selfProtectionObserver struct {
	next budget.RunObserver
	sp   *selfProtection
}

func (o *selfProtectionObserver) Observe(ev budget.RunEvent) {
	if o.next != nil {
		o.next.Observe(ev)
	}
	kind := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ev.Type)), "run.")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	now := time.Now().UTC()
	if (kind == "failed" || kind == "error") && strings.EqualFold(ev.DiagnosticCategory, "quota") && ev.Engine != "" {
		metrics.Default.EngineQuotaErrors.WithLabelValues(ev.Engine).Inc()
		opened, until := o.sp.quotaBreaker.RecordQuotaError(ctx, ev.Engine, ev.ResetsAt, now)
		if opened {
			metrics.Default.EngineQuotaBreakerOpen.WithLabelValues(ev.Engine).Set(1)
			log.Printf("gatewayd: QUOTA CIRCUIT BREAKER OPEN for engine=%s until=%s", ev.Engine, until.Format(time.RFC3339))
		}
	} else if (kind == "completed" || kind == "finished" || kind == "done") && ev.Engine != "" {
		o.sp.quotaBreaker.RecordSuccess(ctx, ev.Engine, now)
		metrics.Default.EngineQuotaBreakerOpen.WithLabelValues(ev.Engine).Set(0)
	}
}

// gateEnqueuer wraps an Enqueuer with the engine QuotaBreaker and fleet BurnRateGuard.
func (p *selfProtection) gateEnqueuer(inner queue.Enqueuer) queue.Enqueuer {
	if p == nil || inner == nil {
		return inner
	}
	return &selfProtectionEnqueuer{sp: p, inner: inner}
}

type selfProtectionEnqueuer struct {
	sp    *selfProtection
	inner queue.Enqueuer
}

func (e *selfProtectionEnqueuer) Enqueue(ctx context.Context, t queue.DispatchTask) (string, error) {
	now := time.Now().UTC()
	if t.Engine != "" {
		if blocked, _, reason := e.sp.quotaBreaker.Check(ctx, t.Engine, now); blocked {
			metrics.Default.BurnRateRejected.WithLabelValues("quota_breaker").Inc()
			return "", fmt.Errorf("%w: %s", queue.ErrEngineQuotaCooldown, reason)
		}
	}
	if err := e.sp.burnRate.CheckAndRecordRun(ctx, t.WorkspaceID, now); err != nil {
		metrics.Default.BurnRateRejected.WithLabelValues("burn_rate").Inc()
		return "", err
	}
	return e.inner.Enqueue(ctx, t)
}

// tickOption provides an automation.TickOption that skips firing automations
// targeting an engine currently in quota cooldown.
func (p *selfProtection) tickOption() automation.TickOption {
	if p == nil {
		return nil
	}
	return automation.WithEngineQuotaHold(func(ctx context.Context, engine string) string {
		if engine == "" {
			return ""
		}
		blocked, _, reason := p.quotaBreaker.Check(ctx, engine, time.Now().UTC())
		if blocked {
			return reason
		}
		return ""
	})
}
