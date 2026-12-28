package eval

import (
	"errors"
	"testing"
)

func TestValidateAndRankPrivateRace(t *testing.T) {
	cands := []RaceCandidate{
		{Label: "claude-sonnet", Engine: "claude", Model: "sonnet"},
		{Label: "cheap-flash", Engine: "opencode", Model: "flash"},
	}
	tooMany := make([]string, 11)
	if !errors.Is(ValidatePrivateRaceSpec(tooMany, cands), ErrRaceTooManyJobs) {
		t.Fatalf("expected ErrRaceTooManyJobs for 11 jobs")
	}
	if err := ValidatePrivateRaceSpec([]string{"j1", "j2"}, cands); err != nil {
		t.Fatalf("unexpected err: %v", err)
	}

	standings, winner := RankPrivateRace(cands, map[string][]RaceJobOutcome{
		"claude-sonnet": {
			{JobID: "j1", RedBeforeOK: true, GreenAfterOK: true, SuiteOK: true, AISpendUSD: 4, HumanReviewMinutes: 5, DurationMS: 12000},
			{JobID: "j2", RedBeforeOK: true, GreenAfterOK: true, SuiteOK: true, AISpendUSD: 4, HumanReviewMinutes: 5, DurationMS: 14000},
		},
		"cheap-flash": {
			{JobID: "j1", RedBeforeOK: true, GreenAfterOK: true, SuiteOK: true, AISpendUSD: 1, HumanReviewMinutes: 10, DurationMS: 8000},
			{JobID: "j2", RedBeforeOK: false, GreenAfterOK: true, SuiteOK: true, AISpendUSD: 1, HumanReviewMinutes: 10, DurationMS: 9000}, // lazy test!
		},
	}, 120)

	if winner != "claude-sonnet" {
		t.Fatalf("expected claude-sonnet winner, got %q (%+v)", winner, standings)
	}
	if standings[0].JobsPassed != 2 || standings[1].JobsPassed != 1 {
		t.Fatalf("unexpected pass counts: %+v", standings)
	}
}
