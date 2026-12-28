package budget

import "time"

// BudgetResumeDecision describes whether a budget-held work item can
// automatically resume after a ceiling increase or cycle reset (#9).
type BudgetResumeDecision struct {
	CanResume       bool   `json:"can_resume"`
	Reason          string `json:"reason"`
	HeadroomTenths  int64  `json:"headroom_tenths"`
}

func EvaluateBudgetResume(spentTenths, newLimitTenths int64, heldAt *time.Time) BudgetResumeDecision {
	if heldAt == nil || heldAt.IsZero() {
		return BudgetResumeDecision{CanResume: false, Reason: "not_budget_held"}
	}
	headroom := newLimitTenths - spentTenths
	if headroom <= 0 {
		return BudgetResumeDecision{CanResume: false, Reason: "insufficient_headroom", HeadroomTenths: headroom}
	}
	return BudgetResumeDecision{
		CanResume:      true,
		Reason:         "budget_headroom_restored",
		HeadroomTenths: headroom,
	}
}
