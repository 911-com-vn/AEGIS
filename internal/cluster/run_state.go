package cluster

import (
	"sort"
	"sync"
	"time"
)

// RunStateStore tracks what the gateway knows about each run: its current or
// terminal status, and which task and workspace it belongs to.
//
// The task/workspace attribution is what makes GET /api/v1/tasks/:id possible.
// Before it, the store held a bare runID -> status map, so the gateway could
// answer "how is run X?" but not "what belongs to task X?" - and a task is the
// unit the budget, the delegation depth and the cancel-tree all operate on
// (arch 10.5).
//
// Still in-memory: a Postgres-backed store is a separate piece of work, and
// this one is written by the NATS consumer on every run event.
type RunStateStore struct {
	mu   sync.RWMutex
	runs map[string]RunRecord
	// byTask is an index so listing a task is not a scan of every run.
	byTask map[string]map[string]struct{}
}

// RunStore is the run-state surface the gateway depends on.
//
// Two implementations exist: RunStateStore (in-process, the dev fallback, and
// what tests use) and PostgresRunStore (durable, selected when a DSN is
// configured). The router, the NATS consumer and the dispatch handler all take
// this interface, so which one is live is a deployment decision rather than a
// code path.
//
// Methods are synchronous and must be safe for concurrent use: the NATS
// consumer calls them from its own goroutine.
//
// A caller with no store passes a true nil INTERFACE. Storing a typed nil
// pointer instead (var s *RunStateStore; var r RunStore = s) makes "r == nil"
// false, so a nil check in the caller passes and the first method call panics
// on a nil receiver - which is exactly how the task endpoints failed once.
type RunStore interface {
	Set(runID, status string)
	SetRecord(rec RunRecord)
	Get(runID string) (string, bool)
	Record(runID string) (RunRecord, bool)
	ListByTask(taskID string) ([]RunRecord, error)
	// ListAll returns every run the store knows about, newest first. Used by
	// the gateway admin endpoint GET /api/v1/runs so the admin console can
	// render the run list without a workspace/task key.
	ListAll() ([]RunRecord, error)
}

// RunRecord is one run as the gateway sees it.
type RunRecord struct {
	RunID       string    `json:"run_id"`
	TaskID      string    `json:"task_id,omitempty"`
	WorkspaceID string    `json:"workspace_id,omitempty"`
	Status      string    `json:"status"`
	// Card columns from migration 0015, surfaced by GET /api/v1/runs so the
	// admin console Runs screen can render lane + prompt preview + created_at.
	Lane          string    `json:"lane,omitempty"`
	PromptPreview string    `json:"prompt_preview,omitempty"`
	// StartedBy is the verified principal that started the run. The first value
	// recorded stays.
	StartedBy string `json:"started_by,omitempty"`
	// ParentRunID is the run whose agent started this one, "" for a root run.
	// The first value recorded stays.
	ParentRunID string `json:"parent_run_id,omitempty"`
	// Operational columns from migration 0041, surfaced by GET /api/v1/runs.
	Engine     string    `json:"engine,omitempty"`
	Model      string    `json:"model,omitempty"`
	NodeID     string    `json:"node_id,omitempty"`
	CostUSD    float64   `json:"cost_usd,omitempty"`
	DurationMS int64     `json:"duration_ms,omitempty"`
	CreatedAt  time.Time `json:"created_at,omitempty"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// Run statuses. Terminal ones are the states a cancel must not move again.
const (
	RunQueued    = "QUEUED"
	RunRunning   = "RUNNING"
	RunCompleted = "COMPLETED"
	RunFailed    = "FAILED"
	RunCancelled = "CANCELLED"
	RunOrphaned  = "ORPHANED"
)

// Terminal reports whether a status is final, so a cancel does not resurrect a
// run that already finished and stop counting it as killed.
func Terminal(status string) bool {
	switch status {
	case RunCompleted, RunFailed, RunCancelled, RunOrphaned:
		return true
	}
	return false
}

// final reports whether a run keeps this status for good. An orphaned run may
// report again.
func final(status string) bool { return Terminal(status) && status != RunOrphaned }

// nextStatus is the status of a run that had one and is given another. Events can
// arrive late, so a run that ended stays ended and one that started stays started.
func nextStatus(had, given string) string {
	if given == "" || final(had) || (had == RunRunning && given == RunQueued) {
		return had
	}
	return given
}

// Stoppable reports whether a cancel still makes sense. An orphaned run may be
// alive on a node the gateway cannot see.
func Stoppable(status string) bool { return status == RunOrphaned || !Terminal(status) }

// maxLineage bounds Lineage. Delegation stops far earlier.
const maxLineage = 32

// Lineage returns a run followed by its ancestors, the root run last. ok is
// false if one of them is unknown, so that callers do not mistake a run whose
// parent is missing for a root.
func Lineage(s RunStore, runID string) (recs []RunRecord, ok bool) {
	for id := runID; id != ""; {
		rec, found := s.Record(id)
		if !found || len(recs) == maxLineage {
			return recs, false
		}
		recs = append(recs, rec)
		id = rec.ParentRunID
	}
	return recs, len(recs) > 0
}

func NewRunStateStore() *RunStateStore {
	return &RunStateStore{
		runs:   map[string]RunRecord{},
		byTask: map[string]map[string]struct{}{},
	}
}

// Set records a run's status, preserving any attribution already known for it.
// Kept so a caller holding only a status does not have to reconstruct the rest.
func (s *RunStateStore) Set(runID, status string) {
	s.SetRecord(RunRecord{RunID: runID, Status: status})
}

// SetRecord records a run. Fields left empty are carried over from the existing
// record, so an event that omits task_id does not erase attribution an earlier
// event supplied.
func (s *RunStateStore) SetRecord(rec RunRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()

	prev := s.runs[rec.RunID]
	if rec.TaskID == "" {
		rec.TaskID = prev.TaskID
	}
	if rec.WorkspaceID == "" {
		rec.WorkspaceID = prev.WorkspaceID
	}
	rec.Status = nextStatus(prev.Status, rec.Status)
	// Card fields follow the same "carry over" rule; created_at sticks with the
	// first moment the run is seen, unchanged forever after.
	if rec.Lane == "" {
		rec.Lane = prev.Lane
	}
	if rec.PromptPreview == "" {
		rec.PromptPreview = prev.PromptPreview
	}
	if prev.StartedBy != "" {
		rec.StartedBy = prev.StartedBy
	}
	if rec.Engine == "" {
		rec.Engine = prev.Engine
	}
	if rec.Model == "" {
		rec.Model = prev.Model
	}
	if rec.NodeID == "" {
		rec.NodeID = prev.NodeID
	}
	// Highest reported cost wins, matching RunAccountant (a mid-run note may
	// carry cost_usd while the terminal event omits it).
	if rec.CostUSD <= prev.CostUSD {
		rec.CostUSD = prev.CostUSD
	}
	if rec.DurationMS <= 0 {
		rec.DurationMS = prev.DurationMS
	}
	if prev.ParentRunID != "" {
		rec.ParentRunID = prev.ParentRunID
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = prev.CreatedAt
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = time.Now()
	}
	rec.UpdatedAt = time.Now()
	s.runs[rec.RunID] = rec

	// Re-index when the task changes, so a run cannot appear under two tasks.
	if prev.TaskID != "" && prev.TaskID != rec.TaskID {
		if m := s.byTask[prev.TaskID]; m != nil {
			delete(m, rec.RunID)
			if len(m) == 0 {
				delete(s.byTask, prev.TaskID)
			}
		}
	}
	if rec.TaskID != "" {
		m := s.byTask[rec.TaskID]
		if m == nil {
			m = map[string]struct{}{}
			s.byTask[rec.TaskID] = m
		}
		m[rec.RunID] = struct{}{}
	}
}

// Get returns the run's status and whether it is known.
func (s *RunStateStore) Get(runID string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.runs[runID]
	return rec.Status, ok
}

// Record returns the full record for a run.
func (s *RunStateStore) Record(runID string) (RunRecord, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.runs[runID]
	return rec, ok
}

// ListByTask returns every run attributed to a task, oldest first. The order is
// stable (UpdatedAt, then RunID) so a caller rendering a tree gets a
// deterministic result rather than map iteration order.

// ListAll returns every run the store knows about, newest first. The
// iteration order is deterministic (UpdatedAt DESC, then RunID ASC) so a
// caller rendering a list gets a stable result rather than map-iteration
// order, which is randomised in Go.
func (s *RunStateStore) ListAll() ([]RunRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]RunRecord, 0, len(s.runs))
	for _, rec := range s.runs {
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].RunID < out[j].RunID
		}
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out, nil
}
func (s *RunStateStore) ListByTask(taskID string) ([]RunRecord, error) {
	if taskID == "" {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	ids := s.byTask[taskID]
	if len(ids) == 0 {
		return nil, nil
	}
	out := make([]RunRecord, 0, len(ids))
	for id := range ids {
		if rec, ok := s.runs[id]; ok {
			out = append(out, rec)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.Before(out[j].UpdatedAt)
		}
		return out[i].RunID < out[j].RunID
	})
	// No error path: an in-process map cannot fail to read.
	return out, nil
}
