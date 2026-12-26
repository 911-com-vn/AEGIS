package spendlimit

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/aegis/aegis/internal/budget"
)

// Checker enforces per-principal and shared-pool rolling ceilings using
// task_budget (0012) as the source of truth for accumulated AI spend.
type Checker struct {
	Store  Store
	Budget budget.TaskBudget
	Now    func() time.Time
}

func NewChecker(store Store, b budget.TaskBudget) *Checker {
	return &Checker{Store: store, Budget: b}
}

func (c *Checker) now() time.Time {
	if c != nil && c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

// PeriodKey returns the rolling period bucket: "2026-12" (month) or
// "2026-W51" (ISO week), always UTC.
func PeriodKey(period string, now time.Time) string {
	now = now.UTC()
	if period == PeriodWeek {
		y, w := now.ISOWeek()
		return fmt.Sprintf("%d-W%02d", y, w)
	}
	return now.Format("2006-01")
}

// PrincipalTaskKey is the task_budget key holding one principal's rolling spend.
func PrincipalTaskKey(workspaceID, principalID, periodKey string) string {
	return "spendlimit:" + workspaceID + ":" + principalID + ":" + periodKey
}

// PoolPattern is the task_budget LIKE pattern for all principals of a
// workspace within one rolling period.
func PoolPattern(workspaceID, periodKey string) string {
	return "spendlimit:" + workspaceID + ":%:" + periodKey
}

func tenthsOfCents(usd float64) int64 {
	if usd <= 0 {
		return 0
	}
	return int64(math.Round(usd * 1000))
}

func usdFromTenths(tenths int64) float64 {
	return float64(tenths) / 1000
}

// Check returns ErrSpendLimitExceeded when a new AI spend of costUSD would
// breach the principal's effective ceiling or the workspace shared pool.
// limit=0 locks immediately (no new AI spend); read paths never call Check.
func (c *Checker) Check(ctx context.Context, workspaceID, principalID string, costUSD float64) error {
	if c == nil || c.Store == nil || workspaceID == "" || principalID == "" {
		return nil // no enforcement configured
	}
	policy, err := c.Store.GetPolicy(ctx, workspaceID)
	if err != nil {
		return err
	}
	period := policy.Period
	if period == "" {
		period = PeriodMonth
	}
	key := PeriodKey(period, c.now())
	limitUSD, unlimited := policy.EffectiveLimit(principalID)
	if !unlimited {
		if limitUSD == 0 {
			return fmt.Errorf("%w: principal %s has limit=0", ErrSpendLimitExceeded, principalID)
		}
		spentTenths, err := c.Store.SpentTenths(ctx, PrincipalTaskKey(workspaceID, principalID, key))
		if err != nil {
			return err
		}
		if usdFromTenths(spentTenths)+costUSD > limitUSD {
			return fmt.Errorf("%w: principal %s spent %.2f of %.2f USD", ErrSpendLimitExceeded,
				principalID, usdFromTenths(spentTenths), limitUSD)
		}
	}
	if policy.SharedLimitUSD > 0 {
		// Shared pool = sum of all principals' rolling spend for this workspace
		// (no dead reservation: only charged amounts count).
		poolTenths, err := c.Store.SpentSumTenths(ctx, PoolPattern(workspaceID, key))
		if err != nil {
			return err
		}
		if usdFromTenths(poolTenths)+costUSD > policy.SharedLimitUSD {
			return fmt.Errorf("%w: shared pool spent %.2f of %.2f USD", ErrSpendLimitExceeded,
				usdFromTenths(poolTenths), policy.SharedLimitUSD)
		}
	}
	return nil
}

// Record adds money already spent to the principal's rolling total. Unlike
// Charge it never refuses: the cost has been incurred, and dropping the run
// that crosses the ceiling would leave the principal below it forever.
func (c *Checker) Record(ctx context.Context, workspaceID, principalID string, costUSD float64) error {
	amount := tenthsOfCents(costUSD)
	if c == nil || c.Store == nil || c.Budget == nil || workspaceID == "" || principalID == "" || amount == 0 {
		return nil
	}
	policy, err := c.Store.GetPolicy(ctx, workspaceID)
	if err != nil {
		return err
	}
	period := policy.Period
	if period == "" {
		period = PeriodMonth
	}
	key := PrincipalTaskKey(workspaceID, principalID, PeriodKey(period, c.now()))
	c.Budget.SetLimit(key, 1<<30)
	if err := c.Budget.TryCharge(ctx, key, int(amount)); err != nil {
		return err
	}
	if rec, ok := c.Store.(SpendRecorder); ok {
		return rec.RecordSpent(ctx, key, amount)
	}
	return nil
}

// Charge checks the ceiling and, when allowed, accumulates costUSD into the
// principal's rolling task_budget row. Callers should invoke Charge before
// enqueuing new AI work.
func (c *Checker) Charge(ctx context.Context, workspaceID, principalID string, costUSD float64) error {
	if err := c.Check(ctx, workspaceID, principalID, costUSD); err != nil {
		return err
	}
	if c == nil || c.Store == nil || c.Budget == nil {
		return nil
	}
	policy, err := c.Store.GetPolicy(ctx, workspaceID)
	if err != nil {
		return err
	}
	period := policy.Period
	if period == "" {
		period = PeriodMonth
	}
	key := PrincipalTaskKey(workspaceID, principalID, PeriodKey(period, c.now()))
	c.Budget.SetLimit(key, 1<<30)
	amount := tenthsOfCents(costUSD)
	if err := c.Budget.TryCharge(ctx, key, int(amount)); err != nil {
		return err
	}
	if rec, ok := c.Store.(SpendRecorder); ok {
		return rec.RecordSpent(ctx, key, amount)
	}
	return nil
}
