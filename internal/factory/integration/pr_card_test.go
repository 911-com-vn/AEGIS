package integration

import (
	"errors"
	"strings"
	"testing"
)

func TestPREvidenceCardRejectsMissingUndoAndIncompleteProof(t *testing.T) {
	valid := PREvidenceCard{
		WorkItemID:    "wi_01TESTCARD",
		Why:           "Fix cart total multiplication by quantity",
		Proof:         PREvidenceProof{Mode: "red_green", BeforeSummary: "FAIL (exit=1)", AfterSummary: "PASS (exit=0)", RedBeforeOK: true, GreenAfterOK: true, SuiteOK: true, Passed: true},
		ReviewScore:   5,
		ReviewRounds:  2,
		ReviewerModel: "codex-gpt-5",
		BuilderModel:  "claude-sonnet-4",
		RiskLevel:     "medium",
		UndoPlan:      "git revert <merge_sha>; no schema or data cleanup needed",
		FilesChanged:  2,
		AddedLines:    14,
		DeletedLines:  3,
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid PR card, got %v", err)
	}
	md := valid.RenderMarkdown()
	for _, want := range []string{"10-Second PR Evidence Card", "Proof (Before", "5/5", "Undo Plan", "AEGIS-Work-Item: wi_01TESTCARD"} {
		if !strings.Contains(md, want) {
			t.Fatalf("rendered card missing %q:\n%s", want, md)
		}
	}

	noUndo := valid
	noUndo.UndoPlan = "n/a"
	if !errors.Is(noUndo.Validate(), ErrUndoPlanRequired) {
		t.Fatalf("expected ErrUndoPlanRequired, got %v", noUndo.Validate())
	}

	lazyProof := valid
	lazyProof.Proof.RedBeforeOK = false
	if !errors.Is(lazyProof.Validate(), ErrProofIncomplete) {
		t.Fatalf("expected ErrProofIncomplete for red_before_ok=false, got %v", lazyProof.Validate())
	}
}
