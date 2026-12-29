package queue

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/hibiken/asynq"

	"github.com/aegis/aegis/internal/cluster"
)

type nodeSpy struct{ nodes []string }

func (s *nodeSpy) PublishDispatch(_ context.Context, node string, _ DispatchTask) error {
	s.nodes = append(s.nodes, node)
	return nil
}

type memAffinity map[string]string

func (m memAffinity) Node(_ context.Context, key string) (string, error) { return m[key], nil }
func (m memAffinity) Bind(_ context.Context, key, node string) error {
	if m[key] == "" {
		m[key] = node
	}
	return nil
}

func (m memAffinity) Lock(context.Context, string) (func(), error) { return func() {}, nil }

func stageTask(kind, engine string) *asynq.Task {
	b, _ := json.Marshal(DispatchTask{
		WorkspaceID: "ws_default", PrincipalID: "usr_a", RunID: "run_1", Prompt: "p", Engine: engine,
		Context: map[string]any{"work_item_id": "wi_1", "kind": kind},
	})
	return asynq.NewTask(TypeName, b)
}

func twoNodes() *cluster.Registry {
	reg := cluster.NewRegistry()
	for _, id := range []string{"node_a", "node_b"} {
		reg.Register(id, time.Now())
	}
	return reg
}

func setLoad(reg *cluster.Registry, id string, load int) {
	st, _ := reg.Get(id)
	st.ActiveLoad = load
	reg.Upsert(st)
}

// The clone of a work item is on the node that ran its first stage.
func TestStagesOfAWorkItemStayOnOneNode(t *testing.T) {
	reg, spy := twoNodes(), &nodeSpy{}
	h := NewDispatchHandler(cluster.NewDispatcher(reg), spy).WithAffinity(memAffinity{}, nil)
	ctx := context.Background()
	if err := h.ProcessTask(ctx, stageTask("stage", "claude")); err != nil {
		t.Fatal(err)
	}
	setLoad(reg, "node_a", 5)
	if err := h.ProcessTask(ctx, stageTask("stage", "claude")); err != nil {
		t.Fatal(err)
	}
	// A foreman turn changes no code, so it goes wherever there is room.
	if err := h.ProcessTask(ctx, stageTask("foreman_turn", "claude")); err != nil {
		t.Fatal(err)
	}
	if got := spy.nodes; len(got) != 3 || got[0] != "node_a" || got[1] != "node_a" || got[2] != "node_b" {
		t.Fatalf("nodes = %v", got)
	}

	// While the node is away the run waits rather than start on a clean clone.
	reg.SetOffline("node_a", time.Now())
	if err := h.ProcessTask(ctx, stageTask("stage", "claude")); err == nil || errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("offline pinned node: %v", err)
	}
	if len(spy.nodes) != 3 {
		t.Fatalf("sent elsewhere: %v", spy.nodes)
	}
}

func TestPinnedNodeThatCannotRunAStageIsReported(t *testing.T) {
	reg, spy := twoNodes(), &nodeSpy{}
	reg.SetLabels("node_a", []string{"engine:claude"})
	reg.SetLabels("node_b", []string{"engine:codex"})
	var reported string
	h := NewDispatchHandler(cluster.NewDispatcher(reg), spy).
		WithAffinity(memAffinity{"wi_1": "node_a"}, func(_ context.Context, task DispatchTask, reason string) {
			reported = task.RunID + ": " + reason
		})
	err := h.ProcessTask(context.Background(), stageTask("stage", "codex"))
	if !errors.Is(err, asynq.SkipRetry) || reported == "" || len(spy.nodes) != 0 {
		t.Fatalf("err=%v reported=%q nodes=%v", err, reported, spy.nodes)
	}
}

type slowSpy struct {
	reg   *cluster.Registry
	began chan string
}

func (s slowSpy) PublishDispatch(_ context.Context, node string, _ DispatchTask) error {
	setLoad(s.reg, node, 5)
	s.began <- node
	time.Sleep(50 * time.Millisecond)
	return nil
}

// The winner of a bestOf stage is promoted on the work item's node, so every
// attempt has to run there.
func TestAttemptsQueuedTogetherLandOnOneNode(t *testing.T) {
	reg := twoNodes()
	spy := slowSpy{reg, make(chan string, 2)}
	h := NewDispatchHandler(cluster.NewDispatcher(reg), spy).WithAffinity(memAffinity{}, nil)
	attempt := func(slot string) DispatchTask {
		return DispatchTask{PrincipalID: "usr_a", RunID: "run_" + slot, Engine: "claude",
			Context: map[string]any{"work_item_id": "wi_1", "kind": "stage", "branch_slot": slot}}
	}
	done := make(chan error, 2)
	go func() { done <- h.dispatch(context.Background(), attempt("attempt-1")) }()
	first := <-spy.began
	go func() { done <- h.dispatch(context.Background(), attempt("attempt-2")) }()
	second := <-spy.began
	for i := 0; i < 2; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if first != second {
		t.Fatalf("attempts ran on %s and %s", first, second)
	}
}
