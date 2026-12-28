package memory

import (
	"testing"
	"time"
)

func TestEvaluateSessionRotation_AdapterAware(t *testing.T) {
	now := time.Now().UTC()

	// Claude has confirmed native context management -> never threshold-rotated.
	claudeAdv := EvaluateSessionRotation(AgentTaskSession{
		AdapterType:           "claude",
		RunCount:              500,
		CumulativeInputTokens: 5_000_000,
		CreatedAt:             now.Add(-200 * time.Hour),
	}, now)
	if claudeAdv.ShouldRotate || claudeAdv.Reason != "adapter_native_managed" {
		t.Fatalf("expected claude native managed, got %+v", claudeAdv)
	}

	// OpenCode exceeds 800k input tokens -> should rotate.
	ocAdv := EvaluateSessionRotation(AgentTaskSession{
		AdapterType:           "opencode",
		RunCount:              5,
		CumulativeInputTokens: 900_000,
		CreatedAt:             now.Add(-2 * time.Hour),
	}, now)
	if !ocAdv.ShouldRotate || ocAdv.Reason != "max_raw_input_tokens_exceeded" {
		t.Fatalf("expected opencode token rotation, got %+v", ocAdv)
	}
}

func TestComputeContextDelta_SkipsUnchangedKeepsEdited(t *testing.T) {
	desc := "Implement multi-tenant memory pool with LRU curation."
	c1 := CommentBlock{ID: "msg_1", Body: "Keep migrations up-only."}
	c2 := CommentBlock{ID: "msg_2", Body: "Add Blind Review filter."}

	// First turn: nothing omitted.
	first := ComputeContextDelta(ContextHashes{}, desc, []CommentBlock{c1, c2})
	if !first.IncludeDescription || len(first.DeltaComments) != 2 || first.OmittedBlocks != 0 {
		t.Fatalf("unexpected first delta: %+v", first)
	}

	// Second turn: desc + c1 unchanged, c2 edited, c3 added.
	c2Edited := CommentBlock{ID: "msg_2", Body: "Add Blind Review filter + unit test."}
	c3 := CommentBlock{ID: "msg_3", Body: "Ready for E2E."}
	second := ComputeContextDelta(first.NextHashes, desc, []CommentBlock{c1, c2Edited, c3})
	if second.IncludeDescription {
		t.Fatalf("expected unchanged description to be omitted")
	}
	if second.OmittedBlocks != 2 || second.SavedChars <= 0 {
		t.Fatalf("expected 2 omitted blocks (desc+c1), got %+v", second)
	}
	if len(second.DeltaComments) != 2 || second.DeltaComments[0].ID != "msg_2" || second.DeltaComments[1].ID != "msg_3" {
		t.Fatalf("expected edited msg_2 and new msg_3, got %+v", second.DeltaComments)
	}
}
