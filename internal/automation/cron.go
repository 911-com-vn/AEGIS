// Package automation - F19 CronTick extension (spec §7.5).
// F13 interval Tick / OccurrenceID / fireAutomation live in automation.go and
// are deliberately untouched: legacy schedules keep their exact semantics.
package automation

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/robfig/cron/v3"
)

// TriggerCron extends the F13 TriggerKind enum without editing automation.go.
const TriggerCron TriggerKind = "cron"

// FactoryAutomation is one materialized row of automations (migration 0020)
// relevant to cron / event triggers.
type FactoryAutomation struct {
	ID                   string         `json:"automation_id"`
	Name                 string         `json:"name,omitempty"`
	FactoryID            string         `json:"factory_id,omitempty"`
	WorkspaceID          string         `json:"workspace_id"`
	Enabled              bool           `json:"enabled"`
	TriggerSpec          map[string]any `json:"trigger_spec"`
	TargetWorker         string         `json:"target_worker,omitempty"`
	TargetStage          string         `json:"target_stage,omitempty"`
	TargetOverrides      map[string]any `json:"target_overrides,omitempty"`
	DefinitionSnapshotID string         `json:"definition_snapshot_id,omitempty"`
	Prompt               string         `json:"prompt,omitempty"`
	DisplayName          string         `json:"display_name,omitempty"`
	TriggerIndex         int            `json:"trigger_index,omitempty"`
	LastRunID            string         `json:"last_run_id,omitempty"`
	LastStatus           string         `json:"last_status,omitempty"`
	LastOccurrence       string         `json:"last_occurrence,omitempty"`
	LastFiredAt          time.Time      `json:"last_fired_at,omitempty"`
	CreatedAt            time.Time      `json:"created_at,omitempty"`
	SkipReason           string         `json:"skip_reason,omitempty"`
	IsTest               bool           `json:"is_test,omitempty"`
	PausedConnection     bool           `json:"paused_connection,omitempty"`
	CreatedBy            string         `json:"created_by,omitempty"`
}

// CronStore is the persistence surface for CronTick.
type CronStore interface {
	ListCron(ctx context.Context) ([]FactoryAutomation, error)
	// MarkFiredIfAbsent is the DB backstop CAS on last_occurrence:
	// UPDATE automations SET last_occurrence=$occ ... WHERE id=$id
	//   AND last_occurrence IS DISTINCT FROM $occ
	// It returns true when this caller won the occurrence.
	MarkFiredIfAbsent(ctx context.Context, id, occurrence string, at time.Time) (bool, error)
}

// CronCreateFunc creates the work item for one cron occurrence (source=cron).
type CronCreateFunc func(ctx context.Context, a FactoryAutomation, occurrence string, scheduledAt time.Time) error

// CronOption configures optional F19 admission control (D19.10).
type CronOption func(*cronOptions)

type cronOptions struct {
	admission      *integration.Admission
	source         string
	authorityChain string
	maxSpread      time.Duration
	isFactoryPaused func(ctx context.Context, factoryID string) bool
	onSkip          func(ctx context.Context, automationID, reason string)
	startHold       func(ctx context.Context, a FactoryAutomation) string
}

// WithStartHold skips a due occurrence while fn says why its work could not start.
func WithStartHold(fn func(ctx context.Context, a FactoryAutomation) string) CronOption {
	return func(o *cronOptions) { o.startHold = fn }
}

func WithCronAdmission(a *integration.Admission, source, chain string) CronOption {
	return func(o *cronOptions) { o.admission, o.source, o.authorityChain = a, source, chain }
}

// WithCronSpread enables deterministic schedule spread jitter (#23) during CronTick.
func WithCronSpread(maxSpread time.Duration) CronOption {
	return func(o *cronOptions) { o.maxSpread = maxSpread }
}

// WithFactoryPauseChecker skips firing cron automations for paused factories (F15-Δ1).
func WithFactoryPauseChecker(fn func(ctx context.Context, factoryID string) bool) CronOption {
	return func(o *cronOptions) { o.isFactoryPaused = fn }
}

// WithCronSkipRecorder records skip_reason when a due cron automation is skipped.
func WithCronSkipRecorder(fn func(ctx context.Context, automationID, reason string)) CronOption {
	return func(o *cronOptions) { o.onSkip = fn }
}

// cronParser supports 5-field cron expressions and @descriptors in UTC.
var cronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

// ParseCronExpression parses a UTC cron expression or descriptor.
func ParseCronExpression(expr string) (cron.Schedule, error) {
	return cronParser.Parse(expr)
}

// ScheduledBefore returns the last scheduled time <= now and the next time > now.
func ScheduledBefore(sched cron.Schedule, now time.Time) (prev, next time.Time, ok bool) {
	now = now.UTC()
	const day = 24 * time.Hour
	// A schedule can only be walked forward, so start close to now and go back
	// further for one that fires rarely. A single long walk is far too many
	// steps for one that fires every few minutes.
	for _, back := range []time.Duration{time.Hour, day, 32 * day, 2 * 366 * day} {
		last := time.Time{}
		for next = sched.Next(now.Add(-back)); !next.IsZero() && !next.After(now); next = sched.Next(next) {
			last = next
		}
		if next.IsZero() {
			return time.Time{}, time.Time{}, false
		}
		if !last.IsZero() {
			return last, next, true
		}
	}
	return time.Time{}, time.Time{}, false
}

// CronOccurrenceID is "<automation_id>:<scheduled_unix_utc>" (§2.1).
func CronOccurrenceID(id string, scheduledAt time.Time) string {
	return id + ":" + strconv.FormatInt(scheduledAt.UTC().Unix(), 10)
}

// CronTick fires every due cron automation at most once per UTC occurrence.
// Missed ticks are skipped (never back-filled). Cross-process mutual exclusion
// uses the same OccurrenceLocker namespace as F13 ("aegis:auto:occ:"+occ)
// plus a DB CAS backstop on automations.last_occurrence.
func CronTick(ctx context.Context, store CronStore, create CronCreateFunc, locker OccurrenceLocker, now time.Time, opts ...CronOption) (int, error) {
	if store == nil || create == nil {
		return 0, errors.New("cron tick: store and create are required")
	}
	now = now.UTC()
	var cfg cronOptions
	for _, opt := range opts {
		opt(&cfg)
	}
	rows, err := store.ListCron(ctx)
	if err != nil {
		return 0, fmt.Errorf("cron tick list: %w", err)
	}
	fired := 0
	for _, a := range rows {
		if !a.Enabled {
			continue
		}
		if a.FactoryID != "" && cfg.isFactoryPaused != nil && cfg.isFactoryPaused(ctx, a.FactoryID) {
			if cfg.onSkip != nil {
				cfg.onSkip(ctx, a.ID, "factory_paused")
			}
			continue
		}
		expr := cronScheduleExpr(a.TriggerSpec)
		if expr == "" {
			continue
		}
		loc, lerr := CronLocation(a.TriggerSpec)
		if lerr != nil {
			return fired, fmt.Errorf("cron tick %s: %w", a.ID, lerr)
		}
		sched, err := ParseCronExpression(expr)
		if err != nil {
			return fired, fmt.Errorf("cron tick %s: invalid schedule %q: %w", a.ID, expr, err)
		}
		prevLocal, nextLocal, ok := ScheduledBefore(sched, now.In(loc))
		if !ok {
			continue
		}
		prev, next := prevLocal.UTC(), nextLocal.UTC()
		// Missed tick: the process woke too late to own this UTC occurrence.
		// Ticker runs every minute, so a delay > 1 min is a missed tick and
		// is skipped, never back-filled. Sub-minute @every schedules get half
		// their interval as grace.
		grace := time.Minute
		if interval := next.Sub(prev); interval > 0 && interval < grace {
			grace = interval / 2
		}
		// F17-Δ6 #23: Deterministic schedule spread when configured. The spread
		// delays the start, so the window has to stay open that much longer;
		// else the tick before is too early and the tick after too late.
		spread := cfg.maxSpread
		if rawSpread, ok := a.TriggerSpec["spread_seconds"].(float64); ok && rawSpread > 0 {
			spread = time.Duration(rawSpread) * time.Second
		}
		if now.Sub(prev) > grace+spread {
			continue
		}
		occ := CronOccurrenceID(a.ID, prev)
		if occ == a.LastOccurrence {
			continue
		}
		isOnce, _ := a.TriggerSpec["once"].(bool)
		if isOnce {
			attemptsF, _ := a.TriggerSpec["once_attempts"].(float64)
			maxAttF, _ := a.TriggerSpec["once_max_attempts"].(float64)
			if maxAttF <= 0 {
				maxAttF = 3
			}
			finished, _ := a.TriggerSpec["once_finished"].(bool)
			retryable, _ := a.TriggerSpec["once_retryable"].(bool)
			decision := EvaluateOnceWait(OnceWaitRecord{
				ID:            a.ID,
				DueAt:         prev,
				Attempts:      int(attemptsF),
				MaxAttempts:   int(maxAttF),
				Finished:      finished,
				LastRetryable: retryable,
			}, now)
			if decision != "run" && decision != "retry" {
				continue
			}
		}
		if spread > 0 && !IsScheduleDue(prev, now, a.ID, occ, isOnce, spread) {
			continue
		}
		if cfg.startHold != nil && a.FactoryID != "" {
			if why := cfg.startHold(ctx, a); why != "" {
				if cfg.onSkip != nil {
					cfg.onSkip(ctx, a.ID, why)
				}
				continue
			}
		}
		ttl := next.Sub(prev)
		if ttl < time.Minute {
			ttl = time.Minute
		}
		if locker != nil {
			acquired, lerr := locker.Acquire(ctx, "aegis:auto:occ:"+occ, ttl)
			if lerr != nil {
				return fired, fmt.Errorf("cron tick lock %s: %w", occ, lerr)
			}
			if !acquired {
				continue
			}
		}
		if cfg.admission != nil {
			rel, aerr := cfg.admission.Acquire(ctx, a.WorkspaceID)
			if aerr != nil {
				return fired, aerr // defer/re-enqueue, never drop
			}
			won, cerr := store.MarkFiredIfAbsent(ctx, a.ID, occ, now)
			if cerr == nil && won {
				cerr = create(ctx, a, occ, prev)
			}
			rel()
			if cerr != nil {
				return fired, cerr
			}
			if won {
				fired++
			}
			continue
		}
		won, err := store.MarkFiredIfAbsent(ctx, a.ID, occ, now)
		if err != nil {
			return fired, err
		}
		if !won {
			continue
		}
		if err := create(ctx, a, occ, prev); err != nil {
			return fired, fmt.Errorf("cron tick create %s: %w", a.ID, err)
		}
		fired++
	}
	return fired, nil
}

func cronScheduleExpr(spec map[string]any) string {
	sched, ok := spec["schedule"].(map[string]any)
	if !ok {
		return ""
	}
	expr, _ := sched["cron"].(string)
	return expr
}

// NextDueAt computes the next UTC fire time for a cron trigger spec.
func NextDueAt(spec map[string]any, after time.Time) (*time.Time, error) {
	expr := cronScheduleExpr(spec)
	if expr == "" {
		return nil, nil
	}
	loc, err := CronLocation(spec)
	if err != nil {
		return nil, err
	}
	sched, err := ParseCronExpression(expr)
	if err != nil {
		return nil, err
	}
	next := sched.Next(after.In(loc)).UTC()
	return &next, nil
}

// MemoryCronStore is a deterministic in-memory CronStore for tests.
type MemoryCronStore struct {
	mu   sync.Mutex
	rows map[string]FactoryAutomation
}

func NewMemoryCronStore(rows ...FactoryAutomation) *MemoryCronStore {
	s := &MemoryCronStore{rows: map[string]FactoryAutomation{}}
	for _, r := range rows {
		s.rows[r.ID] = r
	}
	return s
}

func (s *MemoryCronStore) ListCron(context.Context) ([]FactoryAutomation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]FactoryAutomation, 0, len(s.rows))
	for _, r := range s.rows {
		out = append(out, r)
	}
	return out, nil
}

func (s *MemoryCronStore) MarkFiredIfAbsent(_ context.Context, id, occurrence string, at time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rows[id]
	if !ok || r.LastOccurrence == occurrence {
		return false, nil
	}
	r.LastOccurrence = occurrence
	r.LastFiredAt = at.UTC()
	s.rows[id] = r
	return true, nil
}

// Get returns one row (test helper).
func (s *MemoryCronStore) Get(id string) (FactoryAutomation, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rows[id]
	return r, ok
}
