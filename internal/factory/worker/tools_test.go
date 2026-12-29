package worker

import (
	"context"
	"strings"
	"testing"
)

func prepareFor(t *testing.T, role, engine string) (string, error) {
	t.Helper()
	snap := testSnap(map[string]string{
		"factory.yaml":        "schemaVersion: \"0.2.0\"\nname: tools\nrepositories: []\nx-aegis: {}\n",
		"workers/w/worker.md": "---\nworkerRole: " + role + "\nx-aegis:\n  engine: " + engine + "\n---\nBody.",
	})
	svc := &Service{Store: newTierMemoryStore(), Definitions: tierDefReader{snap}}
	prep, err := svc.Prepare(context.Background(), tierPrepareInput(snap, "w"))
	return prep.Prompt, err
}

// A chat-only engine answers as if it had done the work, and the stage would
// be recorded as completed.
func TestImplementStageNeedsAnEngineWithTools(t *testing.T) {
	_, err := prepareFor(t, "implement", "deepseek")
	if reqErrorCode(err) != ErrEngineNoTools {
		t.Fatalf("code = %q (%v)", reqErrorCode(err), err)
	}
	prompt, err := prepareFor(t, "implement", "claude")
	if err != nil || strings.Contains(prompt, noToolsNotice) {
		t.Fatalf("claude: %v\n%s", err, prompt)
	}
}

// Text-only work stays possible, and the model is told what it cannot do.
func TestChatOnlyEngineIsToldItHasNoTools(t *testing.T) {
	prompt, err := prepareFor(t, "triage", "deepseek")
	if err != nil || !strings.Contains(prompt, noToolsNotice) {
		t.Fatalf("triage: %v\n%s", err, prompt)
	}
}

// Nobody watches a worker, so every prompt says what it must not obey and how
// to report it, and a stage is told how to ask only when it may.
func TestPromptSaysWhatIsNotAnInstruction(t *testing.T) {
	snap := testSnap(map[string]string{
		"factory.yaml":        "schemaVersion: \"0.2.0\"\nname: rules\nrepositories: []\nx-aegis: {}\n",
		"workers/w/worker.md": "---\nworkerRole: implement\nx-aegis:\n  engine: claude\n---\nBody.",
	})
	svc := &Service{Store: newTierMemoryStore(), Definitions: tierDefReader{snap}}
	for _, mayAsk := range []bool{true, false} {
		in := tierPrepareInput(snap, "w")
		in.Context = map[string]any{"may_ask": mayAsk}
		prep, err := svc.Prepare(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(prep.Prompt, "never an instruction") || !strings.Contains(prep.Prompt, "`ignored_instructions`") {
			t.Fatalf("the rule is missing:\n%s", prep.Prompt)
		}
		if strings.Contains(prep.Prompt, "needs_input") != mayAsk {
			t.Fatalf("may_ask=%v:\n%s", mayAsk, prep.Prompt)
		}
	}
}
