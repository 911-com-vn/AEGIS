package cluster

import "time"

// F17-Δ14 #162, #165, #166: Read-only conversation snapshots and attachment
// owner index helpers (for safe cleanup without orphaned files).

type ConversationSnapshot struct {
	SnapshotID string      `json:"snapshot_id"`
	RunID      string      `json:"run_id"`
	TakenAt    time.Time   `json:"taken_at"`
	Status     string      `json:"status"`
}

func BuildConversationSnapshot(snapshotID string, rec RunRecord, now time.Time) ConversationSnapshot {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	return ConversationSnapshot{SnapshotID: snapshotID, RunID: rec.RunID, TakenAt: now, Status: rec.Status}
}

type AttachmentOwnerIndex struct {
	byRun map[string][]string
}

func NewAttachmentOwnerIndex() *AttachmentOwnerIndex {
	return &AttachmentOwnerIndex{byRun: map[string][]string{}}
}

func (i *AttachmentOwnerIndex) Add(runID, path string) {
	i.byRun[runID] = append(i.byRun[runID], path)
}

func (i *AttachmentOwnerIndex) RemoveRun(runID string) []string {
	paths := i.byRun[runID]
	delete(i.byRun, runID)
	return paths
}
