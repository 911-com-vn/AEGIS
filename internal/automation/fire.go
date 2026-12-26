package automation

import (
	"context"
	"fmt"
	"time"

	"github.com/aegis/aegis/internal/queue"
)

// defaultLaneLocker serializes triggers of the same automation ID (#25).
var defaultLaneLocker = NewLaneLocker()

// CheckRoutineQuietOutput evaluates whether a routine run output is a quiet
// marker (routine_no_update / NO_REPLY) that should be suppressed (#11, #61).
func CheckRoutineQuietOutput(output, scope string) RoutineOutputDecision {
	return EvaluateRoutineOutput(output, scope)
}

// fireAutomation enqueues one occurrence of an automation and marks it
// fired. Shared by the scheduled Tick and the manual /fire endpoint.
func fireAutomation(ctx context.Context, store AutomationStore, enq queue.Enqueuer, a Automation, occ string, newRunID func() string, now time.Time) error {
	runID := "run_" + newRunID()
	if _, err := enq.Enqueue(ctx, queue.DispatchTask{
		WorkspaceID: a.Template.WorkspaceID,
		PrincipalID: a.Template.PrincipalID,
		TenantID:    a.Template.TenantID,
		TaskID:      "auto:" + a.ID,
		RunID:       runID,
		Lane:        a.Template.Lane,
		Prompt:      a.Template.Prompt,
		Engine:      a.Template.Engine,
	}); err != nil {
		return fmt.Errorf("enqueue automation %s: %w", a.ID, err)
	}
	if err := store.MarkFired(ctx, a.ID, runID, occ, now); err != nil {
		return fmt.Errorf("mark fired automation %s: %w", a.ID, err)
	}
	return nil
}

// FireOnce force-fires one automation NOW (manual/console path): skips the
// due check but keeps occurrence idempotency - a second call in the same
// interval bucket is a no-op, matching the scheduled tick semantics.
func FireOnce(ctx context.Context, store AutomationStore, enq queue.Enqueuer, locker OccurrenceLocker, id string, newRunID func() string, now time.Time) (int, error) {
	var (
		fired int
		err   error
	)
	defaultLaneLocker.InLane(id, func() {
		a, gerr := store.Get(ctx, id)
		if gerr != nil {
			err = gerr
			return
		}
		if !a.Enabled {
			err = fmt.Errorf("automation %s is disabled", id)
			return
		}
		occ := OccurrenceID(a, now)
		if occ == a.LastOccurrence {
			return
		}
		if locker != nil {
			ok, lerr := locker.Acquire(ctx, "aegis:auto:occ:"+occ, time.Duration(a.Trigger.IntervalSeconds)*time.Second+time.Minute)
			if lerr != nil {
				err = fmt.Errorf("acquire lock %s: %w", occ, lerr)
				return
			}
			if !ok {
				return // another instance owns this occurrence
			}
		}
		if ferr := fireAutomation(ctx, store, enq, a, occ, newRunID, now); ferr != nil {
			err = ferr
			return
		}
		fired = 1
	})
	return fired, err
}
