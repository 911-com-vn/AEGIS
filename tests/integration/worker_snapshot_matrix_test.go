// R22 enforcement: F17 workers dispatch only from an immutable per-work-item
// snapshot and the engine matrix; readonly fails closed after router resolution.
package integration

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"github.com/aegis/aegis/internal/factory/blueprint"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/worker"
	"github.com/aegis/aegis/internal/factory/workitem"
)

// ---- narrow in-memory fakes for the worker.Service ------------------------

type r22Store struct {
	mu    sync.Mutex
	snaps map[string]worker.WorkerSnapshot
	invs  map[string]worker.WorkerInvocation
}

func newR22Store() *r22Store {
	return &r22Store{snaps: map[string]worker.WorkerSnapshot{}, invs: map[string]worker.WorkerInvocation{}}
}

func key(wi, name string) string { return wi + "|" + name }

func (s *r22Store) UpsertSnapshot(_ context.Context, sn worker.WorkerSnapshot) (worker.WorkerSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := key(sn.WorkItemID, sn.WorkerName)
	if existing, ok := s.snaps[k]; ok {
		return existing, nil // immutable, ON CONFLICT DO NOTHING
	}
	s.snaps[k] = sn
	return sn, nil
}

func (s *r22Store) GetSnapshot(_ context.Context, wi, name string) (worker.WorkerSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sn, ok := s.snaps[key(wi, name)]
	if !ok {
		return worker.WorkerSnapshot{}, errors.New("not found")
	}
	return sn, nil
}

func (s *r22Store) ListSnapshots(_ context.Context, wi string) ([]worker.WorkerSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []worker.WorkerSnapshot{}
	for _, sn := range s.snaps {
		if sn.WorkItemID == wi {
			out = append(out, sn)
		}
	}
	return out, nil
}

func (s *r22Store) CreateInvocation(_ context.Context, inv worker.WorkerInvocation) (worker.WorkerInvocation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range s.invs {
		if v.RunID == inv.RunID {
			return worker.WorkerInvocation{}, errors.New("duplicate run_id")
		}
	}
	s.invs[inv.ID] = inv
	return inv, nil
}

func (s *r22Store) GetInvocation(_ context.Context, runID string) (worker.WorkerInvocation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range s.invs {
		if v.RunID == runID {
			return v, nil
		}
	}
	return worker.WorkerInvocation{}, errors.New("not found")
}

func (s *r22Store) MarkInvocation(_ context.Context, runID, state, errCode, errMsg string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, v := range s.invs {
		if v.RunID == runID {
			v.State, v.ErrorCode, v.Error = state, errCode, errMsg
			s.invs[id] = v
			return nil
		}
	}
	return errors.New("not found")
}

func (s *r22Store) countInvocations() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.invs)
}

type r22DefReader struct{ snap definition.Snapshot }

func (d r22DefReader) Snapshot(_ context.Context, _ string) (definition.Snapshot, error) {
	return d.snap, nil
}
func (d r22DefReader) ActiveDefinition(_ context.Context, _ string) (definition.Snapshot, error) {
	return d.snap, nil
}

func r22Snap(files map[string]string) definition.Snapshot {
	out := make([]definition.File, 0, len(files))
	for p, c := range files {
		out = append(out, definition.File{Path: p, Content: c})
	}
	return definition.Snapshot{ID: "fdef_r22", FactoryID: "fac_r22", Files: out}
}

func r22StageReq(snap definition.Snapshot, stage, workerName string) workitem.StageRequest {
	return workitem.StageRequest{
		WorkItem: workitem.WorkItem{
			ID: "wi_r22", FactoryID: "fac_r22", DefinitionSnapshotID: snap.ID,
			WorkspaceID: "ws_r22", CreatedBy: "user_r22", BudgetTaskID: "bt_r22",
			BudgetLimitTenths: 5000, Title: "Implement auth", Body: "Add MFA",
		},
		Snapshot: snap, StageName: stage, StageRunID: "sr_r22", RunID: "run_r22",
		Attempt: 1, TaskClass: "code",
		StageSpec: blueprint.StageSpec{
			Worker: workerName, Prompt: "Implement the requested change.", TaskClass: "code",
		},
		Context: map[string]any{"grounding": "trusted knowledge base"},
	}
}

func workerRuntimeError(t *testing.T, err error) string {
	t.Helper()
	var re *worker.RuntimeError
	if errors.As(err, &re) {
		return re.Code
	}
	return ""
}

// R22: Go ValidEngine must match the authoritative node-daemon engine matrix.
func TestR22EngineMatrixParity(t *testing.T) {
	cmd := exec.Command("node", "--input-type=module", "-e",
		"import { ENGINES } from './node-daemon/executors/engine_matrix.mjs'; console.log(Object.keys(ENGINES).sort().join(','))")
	cmd.Dir = "../.."
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("read engine_matrix.mjs via node: %v", err)
	}
	keys := strings.Split(strings.TrimSpace(string(out)), ",")
	if len(keys) == 0 {
		t.Fatal("engine matrix has no engines")
	}
	for _, k := range keys {
		if !worker.ValidEngine(k) {
			t.Errorf("Go ValidEngine(%q) = false; engine matrix declares it", k)
		}
	}
	for _, k := range []string{"claude", "codex", "agy", "qodercli", "deepseek", "acp", "mock"} {
		if !worker.ValidEngine(k) {
			t.Errorf("Go ValidEngine(%q) = false", k)
		}
	}
}

// R22: immutable snapshot + readonly fail-closed AFTER router resolution.
func TestR22SnapshotImmutabilityAndReadonlyAfterRouter(t *testing.T) {
	factory := `schemaVersion: "0.2.0"
name: test-factory
repositories: []
x-aegis:
  isolation: gvisor
`
	reviewer := "---\nworkerRole: review\nx-aegis:\n  model: router:r\n---\nYou are a reviewer."
	files := map[string]string{
		"factory.yaml":                  factory,
		"routers/r.yaml":                "x-aegis:\n  type: prompt\n  default: local-model\n  rules:\n    - when: { stage: review }\n      engine: deepseek\n      model: local-model\n      tier: local\n",
		"workers/reviewer/worker.md":    reviewer,
		"workers/implementer/worker.md": "---\nworkerRole: implement\nx-aegis:\n  model: router:r\n---\nYou are an implementer.",
	}
	snap := r22Snap(files)
	store := newR22Store()
	svc := &worker.Service{
		Store: store, Definitions: r22DefReader{snap: snap}, WorkspaceMode: "hybrid",
		SovereignLocalModels: map[string]bool{"local-model": true, "agy-local": true},
	}

	// Review role defaults to readonly; router switches to deepseek (toolRestriction: none).
	_, err := svc.Prepare(context.Background(), r22StageReq(snap, "review", "reviewer"))
	if code := workerRuntimeError(t, err); code != worker.ErrProfileUnsupported {
		t.Fatalf("readonly after router to agy: got %q (%v), want %s", code, err, worker.ErrProfileUnsupported)
	}
	if store.countInvocations() != 0 {
		t.Fatal("fail-closed readonly must not create an invocation")
	}

	// Non-readonly worker resolves via default rule on the same router.
	prep, err := svc.Prepare(context.Background(), r22StageReq(snap, "implement", "implementer"))
	if err != nil {
		t.Fatalf("Prepare implement: %v", err)
	}
	if prep.Engine != worker.EngineClaude || prep.Model != "local-model" {
		t.Errorf("resolved engine/model = %q/%q, want claude/local-model", prep.Engine, prep.Model)
	}
	if !strings.Contains(prep.Prompt, "Implement the requested change.") {
		t.Error("stage prompt missing from composed prompt")
	}
	if strings.Count(prep.Prompt, "trusted knowledge base") != 1 {
		t.Error("grounding must appear exactly once")
	}
	if idx := strings.Index(prep.Prompt, `<aegis-context trust="knowledge">`); idx < 0 ||
		!strings.HasSuffix(strings.TrimSpace(prep.Prompt), "</aegis-context>") {
		t.Error("grounding must be last and wrapped in the knowledge tag")
	}
	foundIso := false
	for _, l := range prep.RunnerLabels {
		if l == "isolation:gvisor" {
			foundIso = true
		}
	}
	if !foundIso {
		t.Errorf("gateway must add isolation:gvisor to RunnerLabels, got %v", prep.RunnerLabels)
	}
	if store.countInvocations() != 1 {
		t.Fatalf("want 1 invocation, got %d", store.countInvocations())
	}
	snapBefore, err := store.GetSnapshot(context.Background(), "wi_r22", "implementer")
	if err != nil {
		t.Fatalf("GetSnapshot: %v", err)
	}

	// Simulate a definition change AFTER the pin; the existing snapshot must win.
	mutated := r22Snap(map[string]string{
		"factory.yaml":                  factory,
		"routers/r.yaml":                files["routers/r.yaml"],
		"workers/implementer/worker.md": "---\nworkerRole: implement\nx-aegis:\n  model: router:r\n---\nMUTATED instructions",
	})
	svc.Definitions = r22DefReader{snap: mutated}
	req2 := r22StageReq(mutated, "implement", "implementer")
	req2.RunID = "run_r22_2"
	prep2, err := svc.Prepare(context.Background(), req2)
	if err != nil {
		t.Fatalf("Prepare after definition change: %v", err)
	}
	if prep2.Prompt != prep.Prompt || prep2.PromptSHA256 != prep.PromptSHA256 {
		t.Error("prompt changed after definition mutation: snapshot is not immutable")
	}
	snapAfter, _ := store.GetSnapshot(context.Background(), "wi_r22", "implementer")
	if snapAfter.SnapshotSHA256 != snapBefore.SnapshotSHA256 || snapAfter.Instructions != snapBefore.Instructions {
		t.Error("worker snapshot was mutated")
	}
}
