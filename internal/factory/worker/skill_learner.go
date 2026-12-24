package worker

import "time"

// F17-Δ10 #73: Local skill learner drafts a skill candidate from a successful
// run without auto-publishing (human approval required).

type SkillDraft struct {
	Name      string    `json:"name"`
	SourceRun string    `json:"source_run"`
	Summary   string    `json:"summary"`
	Status    string    `json:"status"` // draft | approved | rejected
	CreatedAt time.Time `json:"created_at"`
}

func ProposeSkillDraft(name, runID, summary string, now time.Time) SkillDraft {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return SkillDraft{Name: name, SourceRun: runID, Summary: summary, Status: "draft", CreatedAt: now}
}
