package automation

import (
	"context"
	"fmt"
	"time"

	"github.com/aegis/aegis/internal/queue"
)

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
	a, err := store.Get(ctx, id)
	if err != nil {
		return 0, err
	}
	if !a.Enabled {
		return 0, fmt.Errorf("automation %s is disabled", id)
	}
	occ := OccurrenceID(a, now)
	if occ == a.LastOccurrence {
		return 0, nil
	}
	if locker != nil {
		ok, lerr := locker.Acquire(ctx, "aegis:auto:occ:"+occ, time.Duration(a.Trigger.IntervalSeconds)*time.Second+time.Minute)
		if lerr != nil {
			return 0, fmt.Errorf("acquire lock %s: %w", occ, lerr)
		}
		if !ok {
			return 0, nil // another instance owns this occurrence
		}
	}
	if err := fireAutomation(ctx, store, enq, a, occ, newRunID, now); err != nil {
		return 0, err
	}
	return 1, nil
}
