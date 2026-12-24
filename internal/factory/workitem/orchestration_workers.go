package workitem

import (
	"sync"
	"time"
)

// F17-Δ7 #27: Orchestration session workers tracker (coordinator <-> N workers)
// (adapted from Orca `orchestration-session-workers.ts`).

type WorkerState struct {
	WorkerID      string    `json:"worker_id"`
	CoordinatorID string    `json:"coordinator_id"`
	Status        string    `json:"status"` // running | completed | failed | cancelled
	UpdatedAt     time.Time `json:"updated_at"`
}

type OrchestrationSummary struct {
	CoordinatorID string `json:"coordinator_id"`
	Total         int    `json:"total"`
	Running       int    `json:"running"`
	Completed     int    `json:"completed"`
	Failed        int    `json:"failed"`
	Cancelled     int    `json:"cancelled"`
	AllDone       bool   `json:"all_done"`
}

type OrchestrationTracker struct {
	mu      sync.RWMutex
	workers map[string]map[string]WorkerState // coordID -> workerID -> state
}

func NewOrchestrationTracker() *OrchestrationTracker {
	return &OrchestrationTracker{workers: map[string]map[string]WorkerState{}}
}

func (t *OrchestrationTracker) Record(coordID, workerID, status string, now time.Time) {
	if now.IsZero() {
		now = time.Now()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.workers[coordID] == nil {
		t.workers[coordID] = map[string]WorkerState{}
	}
	t.workers[coordID][workerID] = WorkerState{
		WorkerID:      workerID,
		CoordinatorID: coordID,
		Status:        status,
		UpdatedAt:     now,
	}
}

func (t *OrchestrationTracker) Summary(coordID string) OrchestrationSummary {
	t.mu.RLock()
	defer t.mu.RUnlock()
	s := OrchestrationSummary{CoordinatorID: coordID}
	for _, w := range t.workers[coordID] {
		s.Total++
		switch w.Status {
		case "running":
			s.Running++
		case "completed":
			s.Completed++
		case "failed":
			s.Failed++
		case "cancelled":
			s.Cancelled++
		}
	}
	s.AllDone = s.Total > 0 && s.Running == 0
	return s
}
