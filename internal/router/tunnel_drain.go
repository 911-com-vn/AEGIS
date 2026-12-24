package router

import "time"

// F17-Δ6 #33 & #34: Blue/Green WebSocket handoff guard and wave-paced drain
// (adapted from OpenBot `docs/architecture/signal-restart.md`).

const (
	WSCloseServiceRestart      = 1012
	DefaultIngressDrainPerSec  = 10
	DefaultHostDrainWindow     = 90 * time.Second
	DefaultMaxCPUStealPercent  = 10.0
	MaxIngressDrainDurationSec = 900
)

type HandoffCheckInput struct {
	OldSlotReady      bool
	NewSlotRunning    bool
	CPUStealPercent   float64
	LoadAvg1m         float64
	CPUCores          int
	IgnoreLoadGuard   bool
}

func CanStartBlueGreenHandoff(in HandoffCheckInput) (bool, string) {
	if !in.OldSlotReady {
		return false, "old_slot_not_ready"
	}
	if in.NewSlotRunning {
		return false, "both_slots_already_running"
	}
	if in.IgnoreLoadGuard {
		return true, "override"
	}
	if in.CPUStealPercent > DefaultMaxCPUStealPercent {
		return false, "cpu_steal_too_high"
	}
	if in.CPUCores > 0 && in.LoadAvg1m > float64(in.CPUCores) {
		return false, "load_exceeds_cores"
	}
	return true, "ok"
}

// ComputeDrainWaves splits `totalSockets` into balanced waves so a restart
// never creates a reconnect storm against Postgres/Redis.
func ComputeDrainWaves(totalSockets, perSecond int) (waveSize int, waves int) {
	if totalSockets <= 0 {
		return 0, 0
	}
	if perSecond <= 0 {
		perSecond = DefaultIngressDrainPerSec
	}
	waveSize = perSecond
	if totalSockets/waveSize > MaxIngressDrainDurationSec {
		waveSize = (totalSockets + MaxIngressDrainDurationSec - 1) / MaxIngressDrainDurationSec
	}
	waves = (totalSockets + waveSize - 1) / waveSize
	return waveSize, waves
}

// F17-Δ21 #361: Admin Go-Away drain state (OpenBot remote/api/src/admin-go-away.ts).
type AdminGoAwayState struct {
	Draining  bool      `json:"draining"`
	Reason    string    `json:"reason,omitempty"`
	StartedAt time.Time `json:"started_at,omitempty"`
}

// F17-Δ21 #362: WebSocket handoff phase enum.
const (
	HandoffIdle     = "idle"
	HandoffDraining = "draining"
	HandoffComplete = "complete"
)

// F17-Δ21 #363: Bounded ingress queue during gateway handoff.
type BoundedIngressQueue struct {
	cap   int
	items []string
}

func NewBoundedIngressQueue(capacity int) *BoundedIngressQueue {
	if capacity <= 0 {
		capacity = 64
	}
	return &BoundedIngressQueue{cap: capacity}
}

func (q *BoundedIngressQueue) Enqueue(id string) bool {
	if len(q.items) >= q.cap {
		return false
	}
	q.items = append(q.items, id)
	return true
}

func (q *BoundedIngressQueue) Drain() []string {
	out := q.items
	q.items = nil
	return out
}

// F17-Δ21 #364: Batch reconnect IDs to avoid post-restart reconnect storms.
func BatchResumeIDs(ids []string, batchSize int) [][]string {
	if len(ids) == 0 {
		return nil
	}
	if batchSize <= 0 {
		batchSize = DefaultIngressDrainPerSec
	}
	var out [][]string
	for i := 0; i < len(ids); i += batchSize {
		end := i + batchSize
		if end > len(ids) {
			end = len(ids)
		}
		out = append(out, ids[i:end])
	}
	return out
}
