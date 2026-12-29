package workitem

import (
	"context"
	"strings"
	"testing"
)

type sessionResolver struct{}

func (sessionResolver) Prepare(_ context.Context, req StageRequest) (PreparedInvocation, error) {
	return PreparedInvocation{Prompt: req.StageSpec.Prompt, Engine: "claude", SessionID: "sess_1"}, nil
}

func sessionHistoryHarness(t *testing.T, reviewMode string) (*wifHarness, *[][]string) {
	t.Helper()
	h := wifNewHarness(t, map[string]string{
		"factory.yaml": `schemaVersion: "0.2.0"
name: sessions
workerDefaults:
  x-aegis:
    engine: claude
blueprint:
  worker: foreman
  start:
    to: implement
  stages:
    implement:
      worker: foreman
      prompt: Fix it.
      to: review
    review:
      worker: foreman
      prompt: Review it.
` + reviewMode + `      to: end
`,
		"workers/foreman/worker.md": "---\nworkerRole: foreman\n---\nCoordinate.",
	})
	asked := &[][]string{}
	h.svc.cfg.Resolver = sessionResolver{}
	h.svc.cfg.SessionHistory = func(_ context.Context, workspaceID string, earlier []StageRun) string {
		ids := []string{workspaceID}
		for _, r := range earlier {
			ids = append(ids, r.RunID)
		}
		*asked = append(*asked, ids)
		return "what was done"
	}
	ctx := context.Background()
	if err := h.svc.Advance(ctx, h.wi.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.OnRunTerminal(ctx, h.enqueuer.recorded()[0].RunID, "completed", "done", nil, "", ""); err != nil {
		t.Fatal(err)
	}
	if n := len(h.enqueuer.recorded()); n != 2 {
		t.Fatalf("%d runs", n)
	}
	return h, asked
}

func TestNextRunOfASessionCarriesItsHistory(t *testing.T) {
	h, asked := sessionHistoryHarness(t, "")
	tasks := h.enqueuer.recorded()
	if _, has := tasks[0].Context["session_replay"]; has {
		t.Fatal("the first run of a session has no history")
	}
	if tasks[1].Context["session_replay"] != "what was done" || tasks[1].Context["session_last_run"] != tasks[0].RunID {
		t.Fatalf("context: %v", tasks[1].Context)
	}
	if len(*asked) != 1 || strings.Join((*asked)[0], " ") != h.wi.WorkspaceID+" "+tasks[0].RunID {
		t.Fatalf("asked for %v", *asked)
	}
	if strings.Contains(tasks[1].Prompt, "what was done") {
		t.Fatal("only the node knows if the session can be opened")
	}
}

func TestBlindReviewGetsNoHistory(t *testing.T) {
	h, asked := sessionHistoryHarness(t, "      x-aegis:\n        contextMode: blind_review\n")
	task := h.enqueuer.recorded()[1]
	if task.Context["context_mode"] != "blind_review" {
		t.Fatalf("not a blind review: %v", task.Context)
	}
	if task.Context["session_replay"] != nil || task.Context["session_last_run"] != nil || len(*asked) != 0 {
		t.Fatalf("context: %v", task.Context)
	}
}
