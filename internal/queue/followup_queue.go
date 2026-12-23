package queue

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// F17-Δ5 #7: Crash-safe FIFO follow-up message queue with pause, resume,
// cancel, and optional JSON-file persistence so queued steers survive restarts.

type FollowupItem struct {
	ID        string    `json:"id"`
	RunID     string    `json:"run_id"`
	Text      string    `json:"text"`
	Author    string    `json:"author,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type followupState struct {
	Paused map[string]bool           `json:"paused"`
	Items  map[string][]FollowupItem `json:"items"`
}

type FollowupQueue struct {
	mu       sync.Mutex
	filePath string
	state    followupState
}

func NewFollowupQueue(filePath string) (*FollowupQueue, error) {
	q := &FollowupQueue{
		filePath: filePath,
		state: followupState{
			Paused: map[string]bool{},
			Items:  map[string][]FollowupItem{},
		},
	}
	if filePath != "" {
		if raw, err := os.ReadFile(filePath); err == nil {
			_ = json.Unmarshal(raw, &q.state)
			if q.state.Paused == nil {
				q.state.Paused = map[string]bool{}
			}
			if q.state.Items == nil {
				q.state.Items = map[string][]FollowupItem{}
			}
		}
	}
	return q, nil
}

func (q *FollowupQueue) Enqueue(item FollowupItem) error {
	if item.CreatedAt.IsZero() {
		item.CreatedAt = time.Now()
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.state.Items[item.RunID] = append(q.state.Items[item.RunID], item)
	return q.persistLocked()
}

func (q *FollowupQueue) Next(runID string) (FollowupItem, bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.state.Paused[runID] {
		return FollowupItem{}, false, nil
	}
	list := q.state.Items[runID]
	if len(list) == 0 {
		return FollowupItem{}, false, nil
	}
	head := list[0]
	if len(list) == 1 {
		delete(q.state.Items, runID)
	} else {
		q.state.Items[runID] = list[1:]
	}
	if err := q.persistLocked(); err != nil {
		return FollowupItem{}, false, err
	}
	return head, true, nil
}

func (q *FollowupQueue) SetPaused(runID string, paused bool) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if paused {
		q.state.Paused[runID] = true
	} else {
		delete(q.state.Paused, runID)
	}
	return q.persistLocked()
}

func (q *FollowupQueue) Cancel(runID, itemID string) (bool, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	list := q.state.Items[runID]
	for i, it := range list {
		if it.ID == itemID {
			q.state.Items[runID] = append(list[:i], list[i+1:]...)
			return true, q.persistLocked()
		}
	}
	return false, nil
}

func (q *FollowupQueue) List(runID string) []FollowupItem {
	q.mu.Lock()
	defer q.mu.Unlock()
	src := q.state.Items[runID]
	out := make([]FollowupItem, len(src))
	copy(out, src)
	return out
}

func (q *FollowupQueue) persistLocked() error {
	if q.filePath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(q.filePath), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(q.state)
	if err != nil {
		return err
	}
	tmp := q.filePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, q.filePath)
}
