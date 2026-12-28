package integration

import (
	"errors"
	"fmt"
	"strings"
)

var (
	// ErrUndoPlanRequired blocks shipping/approving a PR card without a concrete undo plan.
	ErrUndoPlanRequired = errors.New("pr_card.undo_plan_required")
	// ErrProofIncomplete blocks shipping a PR card whose trusted verification did not pass.
	ErrProofIncomplete = errors.New("pr_card.proof_incomplete")
	// ErrWhyRequired blocks shipping a PR card without a clear problem statement.
	ErrWhyRequired = errors.New("pr_card.why_required")
	// ErrInvalidRiskLevel rejects unknown risk levels.
	ErrInvalidRiskLevel = errors.New("pr_card.invalid_risk_level")
	// ErrInvalidReviewScore rejects review scores outside 0..5.
	ErrInvalidReviewScore = errors.New("pr_card.invalid_review_score")
)

// PREvidenceProof holds the trusted before/after verification evidence shown first
// in the 10-second PR card.
type PREvidenceProof struct {
	Mode            string `json:"mode"` // red_green | regression | benchmark | visual
	BeforeSummary   string `json:"before_summary"`
	AfterSummary    string `json:"after_summary"`
	RedBeforeOK     bool   `json:"red_before_ok"`
	GreenAfterOK    bool   `json:"green_after_ok"`
	SuiteOK         bool   `json:"suite_ok"`
	Passed          bool   `json:"passed"`
	EvidenceURL     string `json:"evidence_url,omitempty"`
}

// PREvidenceCard is the standardized 6-field 10-Second PR Card (Station 4 — Ship).
type PREvidenceCard struct {
	ID            string          `json:"id,omitempty"`
	WorkspaceID   string          `json:"workspace_id,omitempty"`
	FactoryID     string          `json:"factory_id,omitempty"`
	WorkItemID    string          `json:"work_item_id"`
	PRNumber      int             `json:"pr_number,omitempty"`
	Repo          string          `json:"repo,omitempty"`
	Why           string          `json:"why"`
	Proof         PREvidenceProof `json:"proof"`
	ReviewScore   int             `json:"review_score"` // 1..5 from second-opinion model
	ReviewRounds  int             `json:"review_rounds"`
	ReviewerModel string          `json:"reviewer_model"`
	BuilderModel  string          `json:"builder_model"`
	RiskLevel     string          `json:"risk_level"` // low | medium | high
	RiskReasons   []string        `json:"risk_reasons,omitempty"`
	UndoPlan      string          `json:"undo_plan"`
	FilesChanged  int             `json:"files_changed"`
	AddedLines    int             `json:"added_lines"`
	DeletedLines  int             `json:"deleted_lines"`
}

// Validate enforces hard Station-4 Ship invariants:
//   - Why must be non-empty
//   - Trusted Proof must pass (and for red_green mode, both red_before_ok & green_after_ok)
//   - RiskLevel must be one of low, medium, high
//   - UndoPlan must be concrete (>= 15 chars, not a placeholder like "n/a" or "none")
func (c PREvidenceCard) Validate() error {
	if strings.TrimSpace(c.Why) == "" {
		return ErrWhyRequired
	}
	if !c.Proof.Passed {
		return ErrProofIncomplete
	}
	if c.Proof.Mode == "red_green" && (!c.Proof.RedBeforeOK || !c.Proof.GreenAfterOK) {
		return ErrProofIncomplete
	}
	switch c.RiskLevel {
	case "low", "medium", "high":
	default:
		return ErrInvalidRiskLevel
	}
	if c.ReviewScore < 0 || c.ReviewScore > 5 || c.ReviewRounds < 0 {
		return ErrInvalidReviewScore
	}
	undo := strings.TrimSpace(c.UndoPlan)
	lowerUndo := strings.ToLower(undo)
	if len(undo) < 15 || lowerUndo == "none" || lowerUndo == "n/a" || lowerUndo == "tbd" {
		return ErrUndoPlanRequired
	}
	return nil
}

// SizeWarning returns a reviewer cue when a diff exceeds the 100-line or 400-line guidelines.
func (c PREvidenceCard) SizeWarning() string {
	total := c.AddedLines + c.DeletedLines
	if total > 400 {
		return "HIGH-RISK SIZE (>400 lines — consider splitting)"
	}
	if total > 100 {
		return "Over 100-line target"
	}
	return "Compact (<=100 lines)"
}

// RenderMarkdown renders the 6-field 10-Second Evidence Card for GitHub PR bodies
// and Admin Console approval drawers.
func (c PREvidenceCard) RenderMarkdown() string {
	var b strings.Builder
	b.WriteString("## 10-Second PR Evidence Card\n\n")
	fmt.Fprintf(&b, "**Why:** %s\n\n", strings.TrimSpace(c.Why))

	b.WriteString("### Proof (Before → After)\n")
	fmt.Fprintf(&b, "- **Mode:** `%s` | **Passed:** `%v` (Red-Before: `%v`, Green-After: `%v`, Suite: `%v`)\n",
		c.Proof.Mode, c.Proof.Passed, c.Proof.RedBeforeOK, c.Proof.GreenAfterOK, c.Proof.SuiteOK)
	if c.Proof.BeforeSummary != "" {
		fmt.Fprintf(&b, "- **Before:** %s\n", c.Proof.BeforeSummary)
	}
	if c.Proof.AfterSummary != "" {
		fmt.Fprintf(&b, "- **After:** %s\n", c.Proof.AfterSummary)
	}
	if c.Proof.EvidenceURL != "" {
		fmt.Fprintf(&b, "- **Artifact:** %s\n", c.Proof.EvidenceURL)
	}

	b.WriteString("\n### Review, Risk & Undo\n")
	score := "no score"
	if c.ReviewScore > 0 {
		score = fmt.Sprintf("score `%d/5`", c.ReviewScore)
	}
	fmt.Fprintf(&b, "- **Review:** %s after `%d` round(s) (Reviewer: `%s` vs Builder: `%s`)\n",
		score, c.ReviewRounds, c.ReviewerModel, c.BuilderModel)
	riskSummary := strings.Join(c.RiskReasons, ", ")
	if riskSummary == "" {
		riskSummary = "standard"
	}
	fmt.Fprintf(&b, "- **Risk:** `%s` (%s)\n", c.RiskLevel, riskSummary)
	fmt.Fprintf(&b, "- **Undo Plan:** %s\n", strings.TrimSpace(c.UndoPlan))
	fmt.Fprintf(&b, "- **Size:** `%d` file(s), `+%d / -%d` lines — %s\n",
		c.FilesChanged, c.AddedLines, c.DeletedLines, c.SizeWarning())
	if c.WorkItemID != "" {
		fmt.Fprintf(&b, "\nAEGIS-Work-Item: %s\n", c.WorkItemID)
	}
	return b.String()
}
