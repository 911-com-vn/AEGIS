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
