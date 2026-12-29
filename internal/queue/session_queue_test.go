package queue

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/hibiken/asynq"
)

type captureDispatchPub struct {
	mu    sync.Mutex
	tasks []DispatchTask
}

func (p *captureDispatchPub) PublishDispatch(_ context.Context, _ string, t DispatchTask) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tasks = append(p.tasks, t)
	return nil
}

func TestSessionSerializerQueuesSecondRunWithoutBurningAttempts(t *testing.T) {
	reg := cluster.NewRegistry()
	reg.Upsert(cluster.NodeStatus{NodeID: "node_1", Online: true, Active: true, LastHeartbeat: time.Now()})
	disp := cluster.NewDispatcher(reg)
	pub := &captureDispatchPub{}
	ser := NewSessionSerializer()

	h := NewDispatchHandler(disp, pub).WithSessionSerializer(ser)

	t1Payload, _ := json.Marshal(DispatchTask{RunID: "run_s1", WorkspaceID: "ws_1", SessionID: "sess_alpha", Engine: "claude", Prompt: "first"})
	t2Payload, _ := json.Marshal(DispatchTask{RunID: "run_s2", WorkspaceID: "ws_1", SessionID: "sess_alpha", Engine: "claude", Prompt: "second"})

	// First run acquires sess_alpha and dispatches.
	if err := h.ProcessTask(context.Background(), asynq.NewTask("dispatch:run", t1Payload)); err != nil {
		t.Fatalf("first run dispatch failed: %v", err)
	}
	if ser.ActiveRun("sess_alpha") != "run_s1" {
		t.Fatalf("active run = %q, want run_s1", ser.ActiveRun("sess_alpha"))
	}

	// Second run on same session_id MUST wait (errWaiting -> CountsAsFailure == false).
	err2 := h.ProcessTask(context.Background(), asynq.NewTask("dispatch:run", t2Payload))
	if err2 == nil {
		t.Fatalf("expected second run on busy session to wait, got nil")
	}
	if CountsAsFailure(err2) {
		t.Fatalf("waiting on busy session must NOT burn attempt budget: err=%v", err2)
	}
	if len(pub.tasks) != 1 {
		t.Fatalf("expected 1 dispatched task while session busy, got %d", len(pub.tasks))
	}

	// After first run finishes and releases session, second run dispatches cleanly.
	ser.ReleaseRun("run_s1")
	if err := h.ProcessTask(context.Background(), asynq.NewTask("dispatch:run", t2Payload)); err != nil {
		t.Fatalf("second run after release failed: %v", err)
	}
	if len(pub.tasks) != 2 || pub.tasks[1].RunID != "run_s2" {
		t.Fatalf("expected second run dispatched after release, got %+v", pub.tasks)
	}
}

func TestPendingPromptEditRacingWithDispatchHasExactlyOneWinner(t *testing.T) {
	store := NewPendingPromptStore()
	store.Register("run_race", "ws_1", "original prompt")

	// Sequential edit before dispatch succeeds and dispatch receives updated prompt.
	old, err := store.Edit("run_race", "ws_1", "updated prompt")
	if err != nil || old != "original prompt" {
		t.Fatalf("Edit before dispatch: old=%q err=%v", old, err)
	}
	got := store.ClaimForDispatch("run_race", "original prompt")
	if got != "updated prompt" {
		t.Fatalf("ClaimForDispatch = %q, want updated prompt", got)
	}

	// Edit after dispatch started MUST fail with ErrRunAlreadyStarted.
	if _, err := store.Edit("run_race", "ws_1", "too late"); !errors.Is(err, ErrRunAlreadyStarted) {
		t.Fatalf("expected ErrRunAlreadyStarted, got %v", err)
	}

	// Concurrent race: across 100 iterations, every iteration either sees edit win OR claim win, never both failing silently.
	for i := 0; i < 100; i++ {
		st := NewPendingPromptStore()
		st.Register("run_c", "ws_1", "v0")
		var wg sync.WaitGroup
		var editErr error
		var claimed string
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, editErr = st.Edit("run_c", "ws_1", "v1")
		}()
		go func() {
			defer wg.Done()
			claimed = st.ClaimForDispatch("run_c", "v0")
		}()
		wg.Wait()
		if editErr == nil && claimed != "v1" {
			t.Fatalf("iter %d: edit succeeded but dispatch got %q instead of v1", i, claimed)
		}
		if errors.Is(editErr, ErrRunAlreadyStarted) && claimed != "v0" {
			t.Fatalf("iter %d: edit got ErrRunAlreadyStarted but dispatch got %q instead of v0", i, claimed)
		}
	}
}
