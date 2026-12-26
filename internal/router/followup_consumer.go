package router

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/queue"
)

// FollowupDispatcher connects the FIFO follow-up queue (Postgres 0024 or file)
// to live mid-turn steering (NATS) and follow-up run dispatch (Asynq).
type FollowupDispatcher struct {
	OpsDB     *OpsPGStore
	Followups *queue.FollowupQueue
	Runs      cluster.RunStore
	Enqueuer  queue.Enqueuer
	SteerPub  SteerPublisher
}

// SteerIfActive immediately delivers a mid-turn steer over NATS if runID is
// currently QUEUED or RUNNING. Returns true when steered live.
func (d *FollowupDispatcher) SteerIfActive(ctx context.Context, runID, text, principalID string) (bool, error) {
	if d == nil || d.Runs == nil || d.SteerPub == nil || runID == "" || strings.TrimSpace(text) == "" {
		return false, nil
	}
	rec, ok := d.Runs.Record(runID)
	if !ok || cluster.Terminal(rec.Status) {
		return false, nil
	}
	wsID := rec.WorkspaceID
	if wsID == "" {
		wsID = "ws_default"
	}
	payload, err := json.Marshal(map[string]any{
		"run_id":       runID,
		"workspace_id": wsID,
		"text":         text,
		"principal_id": principalID,
		"source":       "followup_steer",
		"ts":           time.Now().UTC().Format(time.RFC3339Nano),
	})
	if err != nil {
		return false, err
	}
	if err := d.SteerPub.PublishSteer(ctx, wsID, runID, payload); err != nil {
		return false, err
	}
	return true, nil
}

// DrainCompletedRun pops at most one queued follow-up item for a terminal runID
// and dispatches it as a follow-up run on the same workspace and task tree.
func (d *FollowupDispatcher) DrainCompletedRun(ctx context.Context, runID string) (string, bool, error) {
	if d == nil || d.Enqueuer == nil || d.Runs == nil || runID == "" {
		return "", false, nil
	}
	rec, ok := d.Runs.Record(runID)
	if !ok || !cluster.Terminal(rec.Status) {
		return "", false, nil
	}

	var itemText, itemAuthor string
	var found bool
	if d.OpsDB != nil {
		pgItem, okPG, err := d.OpsDB.PopNextRunFollowup(ctx, runID)
		if err != nil {
			return "", false, err
		}
		if okPG {
			itemText = pgItem.Text
			itemAuthor = pgItem.Author
			found = true
		}
	}
	if !found && d.Followups != nil {
		qItem, okFile, err := d.Followups.Next(runID)
		if err != nil {
			return "", false, err
		}
		if okFile {
			itemText = qItem.Text
			itemAuthor = qItem.Author
			found = true
		}
	}
	if !found {
		return "", false, nil
	}

	wsID := rec.WorkspaceID
	if wsID == "" {
		wsID = "ws_default"
	}
	taskID := rec.TaskID
	if taskID == "" {
		taskID = "tsk_" + newULID()
	}
	lane := rec.Lane
	if lane == "" {
		lane = string(ClassifyLane(itemText, LoadLaneKeywords()))
	}
	nextRunID := "run_" + newULID()
	d.Runs.SetRecord(cluster.RunRecord{
		RunID:         nextRunID,
		TaskID:        taskID,
		WorkspaceID:   wsID,
		Status:        cluster.RunQueued,
		Lane:          lane,
		PromptPreview: promptPreview(itemText),
		StartedBy:     itemAuthor,
		CreatedAt:     time.Now(),
	})

	task := queue.DispatchTask{
		WorkspaceID: wsID,
		PrincipalID: itemAuthor,
		TaskID:      taskID,
		TenantID:    "tnt_default",
		RunID:       nextRunID,
		Lane:        lane,
		Prompt:      itemText,
		Context: map[string]any{
			"followup_of_run_id": runID,
		},
	}
	if _, err := d.Enqueuer.Enqueue(ctx, task); err != nil {
		d.Runs.SetRecord(cluster.RunRecord{
			RunID:       nextRunID,
			TaskID:      taskID,
			WorkspaceID: wsID,
			Status:      cluster.RunFailed,
		})
		return "", false, err
	}
	log.Printf("followup-consumer: dispatched %s as follow-up to %s (task=%s)", nextRunID, runID, taskID)
	return nextRunID, true, nil
}

// DrainPendingTick scans Postgres queued follow-up runs and dispatches one item
// for each run that has reached a terminal state.
func (d *FollowupDispatcher) DrainPendingTick(ctx context.Context) int {
	if d == nil || d.OpsDB == nil {
		return 0
	}
	runIDs, err := d.OpsDB.ListPendingFollowupRunIDs(ctx, 50)
	if err != nil {
		return 0
	}
	dispatched := 0
	for _, rid := range runIDs {
		if _, ok, err := d.DrainCompletedRun(ctx, rid); err == nil && ok {
			dispatched++
		}
	}
	return dispatched
}
