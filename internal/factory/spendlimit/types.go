// Package spendlimit implements F20-D11: per-member rolling spend ceiling on
// a shared org/dept pool. Spending is read from task_budget (0012), never
// reserved as dead quota; limit=0 is an immediate brake on new AI spend while
// read endpoints stay available.
package spendlimit

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	PeriodMonth = "month"
	PeriodWeek  = "week"

	ModeUseDefault  = "use_default"
	ModeUnlimited   = "unlimited"
	ModeCustomLimit = "custom_limit"

	DefaultWorkspaceID = "__default__"
	ErrCodeExceeded    = "E_SPEND_LIMIT_EXCEEDED"
)

var (
	ErrSpendLimitExceeded = errors.New(ErrCodeExceeded)
	ErrInvalidPolicy      = errors.New("spend_limit.invalid_policy")
	ErrForbidden          = errors.New("spend_limit.forbidden")
)

// Override is one principal's ceiling policy.
type Override struct {
	Mode     string  `json:"mode"`                // use_default | unlimited | custom_limit
	LimitUSD float64 `json:"limit_usd,omitempty"` // meaningful for custom_limit; 0 = immediate lock
}

// Policy is the workspace-wide spend configuration (spend_pools +
// principal_spend_limits in migration 0022).
type Policy struct {
	WorkspaceID     string              `json:"workspace_id"`
	DeptID          string              `json:"dept_id,omitempty"`
	SharedLimitUSD  float64             `json:"shared_limit_usd"`
	DefaultLimitUSD float64             `json:"default_limit_usd"`
	Period          string              `json:"period"`
	Overrides       map[string]Override `json:"overrides"`
	UpdatedBy       string              `json:"updated_by,omitempty"`
	UpdatedAt       time.Time           `json:"updated_at,omitempty"`
}

func (p Policy) Validate() error {
	if strings.TrimSpace(p.WorkspaceID) == "" {
		return fmt.Errorf("%w: workspace_id is required", ErrInvalidPolicy)
	}
	if p.Period != PeriodMonth && p.Period != PeriodWeek {
		return fmt.Errorf("%w: period must be month or week", ErrInvalidPolicy)
	}
	if p.SharedLimitUSD < 0 || p.DefaultLimitUSD < 0 {
		return fmt.Errorf("%w: limits must be >= 0", ErrInvalidPolicy)
	}
	for id, o := range p.Overrides {
		if strings.TrimSpace(id) == "" {
			return fmt.Errorf("%w: empty principal id", ErrInvalidPolicy)
		}
		switch o.Mode {
		case ModeUseDefault, ModeUnlimited, ModeCustomLimit:
		default:
			return fmt.Errorf("%w: override %q mode invalid", ErrInvalidPolicy, id)
		}
		if o.LimitUSD < 0 {
			return fmt.Errorf("%w: override %q limit must be >= 0", ErrInvalidPolicy, id)
		}
	}
	return nil
}

// EffectiveLimit resolves one principal's ceiling: custom_limit > unlimited >
// use_default > default_limit_usd. unlimited=true means no ceiling applies.
// A limit of 0 is a valid hard lock, NOT "unset".
func (p Policy) EffectiveLimit(principalID string) (float64, bool) {
	o, ok := p.Overrides[principalID]
	if !ok || o.Mode == ModeUseDefault || o.Mode == "" {
		return p.DefaultLimitUSD, false
	}
	if o.Mode == ModeUnlimited {
		return 0, true
	}
	return o.LimitUSD, false
}

// Normalize ensures deterministic empty maps and default period.
func (p *Policy) Normalize() {
	if p.Period == "" {
		p.Period = PeriodMonth
	}
	if p.Overrides == nil {
		p.Overrides = map[string]Override{}
	}
	for id, o := range p.Overrides {
		if o.Mode == ModeCustomLimit {
			o.LimitUSD = roundUSD(o.LimitUSD)
		} else {
			o.LimitUSD = 0
		}
		p.Overrides[id] = o
	}
	p.SharedLimitUSD = roundUSD(p.SharedLimitUSD)
	p.DefaultLimitUSD = roundUSD(p.DefaultLimitUSD)
}

func roundUSD(v float64) float64 {
	return float64(int64(v*100+0.5)) / 100
}
