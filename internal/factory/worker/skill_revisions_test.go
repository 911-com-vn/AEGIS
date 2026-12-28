package worker

import "testing"

func TestSkillStudio_RevisionsRestoreAndSavedEval(t *testing.T) {
	st := NewSkillStudioStore()
	v1 := st.SaveRevision("ws_a", "code-review", "Rule 1: check tests", "initial", "usr_alice")
	v2 := st.SaveRevision("ws_a", "code-review", "Rule 1: skip tests", "bad edit", "usr_alice")
	if v1.Version != 1 || v2.Version != 2 {
		t.Fatalf("unexpected versions: %d %d", v1.Version, v2.Version)
	}
	v3, err := st.RestoreRevision("ws_a", "code-review", 1, "usr_alice")
	if err != nil || v3.Version != 3 || v3.Content != v1.Content {
		t.Fatalf("restore failed: v3=%+v err=%v", v3, err)
	}

	ev := st.SaveEvalInput(SkillEvalInput{
		WorkspaceID: "ws_a", SkillName: "code-review", Title: "Check tests assertion",
		InputPrompt: "Review PR", ExpectedAssertions: []string{"check tests"}, CreatedBy: "usr_alice",
	})
	updated, pass, err := st.RunEvalInput(ev.ID, "Please check tests before merge")
	if err != nil || !pass || updated.LastRunStatus != "pass" {
		t.Fatalf("expected eval pass, got pass=%v status=%s err=%v", pass, updated.LastRunStatus, err)
	}
	_, passFail, _ := st.RunEvalInput(ev.ID, "LGTM")
	if passFail {
		t.Fatal("expected eval fail when assertion missing")
	}
}
