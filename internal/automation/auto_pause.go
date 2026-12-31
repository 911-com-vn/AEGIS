package automation

import (
	"context"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/metrics"
)

const (
	DefaultMaxConsecutiveFailures      = 5
	DefaultMaxConsecutiveQuotaFailures = 3
	DefaultMinIntervalSeconds          = 60
	DefaultMaxFiresPerHour             = 12
)

// AutoPauseConfig configures automatic pausing of runaway or persistently
// failing automations (WS2).
type AutoPauseConfig struct {
	MaxConsecutiveFailures      int
	MaxConsecutiveQuotaFailures int
}

// AutoPauseConfigFromEnv loads thresholds from AEGIS_AUTO_MAX_CONSECUTIVE_FAILURES
// and AEGIS_AUTO_MAX_CONSECUTIVE_QUOTA.
func AutoPauseConfigFromEnv() AutoPauseConfig {
	return AutoPauseConfig{
		MaxConsecutiveFailures:      envIntOr("AEGIS_AUTO_MAX_CONSECUTIVE_FAILURES", DefaultMaxConsecutiveFailures),
		MaxConsecutiveQuotaFailures: envIntOr("AEGIS_AUTO_MAX_CONSECUTIVE_QUOTA", DefaultMaxConsecutiveQuotaFailures),
	}
}

// MinIntervalSecondsFromEnv returns the minimum allowed interval_seconds for
// interval automations (default 60s; configurable via AEGIS_AUTO_MIN_INTERVAL_SECONDS).
func MinIntervalSecondsFromEnv() int {
	return envIntOr("AEGIS_AUTO_MIN_INTERVAL_SECONDS", DefaultMinIntervalSeconds)
}

// MaxFiresPerHourFromEnv returns the default per-automation hourly fire ceiling
// (default 12/hr; configurable via AEGIS_AUTO_MAX_FIRES_PER_HOUR).
func MaxFiresPerHourFromEnv() int {
	return envIntOr("AEGIS_AUTO_MAX_FIRES_PER_HOUR", DefaultMaxFiresPerHour)
}

func envIntOr(key string, def int) int {
	if raw := strings.TrimSpace(os.Getenv(key)); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return def
}

// SafetyStore is an optional extension implemented by InMemoryAutomationStore
// and PostgresAutomationStore to track consecutive failures and auto-pause
// runaway automations without breaking external mock AutomationStore types.
type SafetyStore interface {
	RecordRunOutcome(ctx context.Context, id string, succeeded bool, isQuota bool, maxFailures, maxQuotaFailures int, reason string, now time.Time) (autoPaused bool, err error)
	ListAutoPaused(ctx context.Context) ([]Automation, error)
}

// AutoPauseObserver wraps a budget.RunObserver and monitors terminal run events
// whose TaskID has prefix "auto:" (matching fireAutomation). After consecutive
// failures (or faster on consecutive quota/429 errors), it automatically pauses
// the automation and records an audit event + Prometheus counter.
type AutoPauseObserver struct {
	next   budget.RunObserver
	store  SafetyStore
	ledger audit.Ledger
	cfg    AutoPauseConfig
	now    func() time.Time
}

// NewAutoPauseObserver constructs an AutoPauseObserver. If store does not
// implement SafetyStore, it returns next unchanged.
func NewAutoPauseObserver(next budget.RunObserver, store AutomationStore, ledger audit.Ledger, cfg AutoPauseConfig) budget.RunObserver {
	ss, ok := store.(SafetyStore)
	if !ok || ss == nil {
		return next
	}
	if cfg.MaxConsecutiveFailures <= 0 {
		cfg.MaxConsecutiveFailures = DefaultMaxConsecutiveFailures
	}
	if cfg.MaxConsecutiveQuotaFailures <= 0 {
		cfg.MaxConsecutiveQuotaFailures = DefaultMaxConsecutiveQuotaFailures
	}
	return &AutoPauseObserver{
		next:   next,
		store:  ss,
		ledger: ledger,
		cfg:    cfg,
		now:    time.Now,
	}
}

// Observe implements budget.RunObserver.
func (o *AutoPauseObserver) Observe(ev budget.RunEvent) {
	if o.next != nil {
		o.next.Observe(ev)
	}
	if !strings.HasPrefix(ev.TaskID, "auto:") {
		return
	}
	kind := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ev.Type)), "run.")
	var succeeded bool
	switch kind {
	case "completed", "finished", "done":
		succeeded = true
	case "failed", "error":
		succeeded = false
	default:
		return
	}
	autoID := strings.TrimPrefix(ev.TaskID, "auto:")
	if autoID == "" {
		return
	}
	isQuota := strings.EqualFold(ev.DiagnosticCategory, "quota")
	reason := ""
	if !succeeded {
		if isQuota {
			reason = fmt.Sprintf("auto-paused after %d consecutive provider quota/429 errors (engine=%s)", o.cfg.MaxConsecutiveQuotaFailures, ev.Engine)
		} else {
			reason = fmt.Sprintf("auto-paused after %d consecutive run failures", o.cfg.MaxConsecutiveFailures)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	paused, err := o.store.RecordRunOutcome(
		ctx,
		autoID,
		succeeded,
		isQuota,
		o.cfg.MaxConsecutiveFailures,
		o.cfg.MaxConsecutiveQuotaFailures,
		reason,
		o.now().UTC(),
	)
	if err != nil {
		log.Printf("automation: auto-pause record outcome for %s: %v", autoID, err)
		return
	}
	if paused {
		metrics.Default.AutomationAutoPaused.Inc()
		log.Printf("automation: AUTO-PAUSED %s (%s)", autoID, reason)
		if o.ledger != nil {
			ws := ""
			if getter, ok := o.store.(AutomationStore); ok {
				if a, gerr := getter.Get(ctx, autoID); gerr == nil {
					ws = a.WorkspaceID
				}
			}
			_, _ = o.ledger.Append(ctx, audit.Event{
				WorkspaceID: ws,
				TaskID:      "auto:" + autoID,
				PrincipalID: "system:auto_pause",
				Action:      "automation.auto_paused",
				Outcome:     reason,
				OccurredAt:  o.now().UTC(),
			})
		}
	}
}
