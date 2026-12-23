package queue

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/hibiken/asynq"
)

type spyPublisher struct {
	calls int
}

func (s *spyPublisher) PublishDispatch(_ context.Context, _ string, _ DispatchTask) error {
	s.calls++
	return nil
}

func TestDispatchHandlerPrincipalGuardBlocksSuspended(t *testing.T) {
	reg := cluster.NewRegistry()
	reg.Register("node_1", time.Now())
	disp := cluster.NewDispatcher(reg)
	pub := &spyPublisher{}

	h := NewDispatchHandler(disp, pub).WithPrincipalGuard(func(_ context.Context, id string) error {
		if id == "usr_banned" {
			return ErrPrincipalSuspended
		}
		return nil
	})

	mkTask := func(principalID string) *asynq.Task {
		b, _ := json.Marshal(DispatchTask{
			WorkspaceID: "ws_default",
			PrincipalID: principalID,
			RunID:       "run_test",
			Prompt:      "hi",
		})
		return asynq.NewTask("dispatch:run", b)
	}

	// Suspended principal: refused with SkipRetry and never published.
	err := h.ProcessTask(context.Background(), mkTask("usr_banned"))
	if !errors.Is(err, ErrPrincipalSuspended) {
		t.Fatalf("expected ErrPrincipalSuspended, got %v", err)
	}
	if !errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("expected asynq.SkipRetry, got %v", err)
	}
	if pub.calls != 0 {
		t.Fatalf("expected 0 dispatches for suspended principal, got %d", pub.calls)
	}

	// Active principal: proceeds normally.
	if err := h.ProcessTask(context.Background(), mkTask("usr_ok")); err != nil {
		t.Fatalf("unexpected error for active principal: %v", err)
	}
	if pub.calls != 1 {
		t.Fatalf("expected 1 dispatch for active principal, got %d", pub.calls)
	}
}
