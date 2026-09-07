// Package queue wraps Asynq for the Gateway's three-lane priority system.
package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/hibiken/asynq"
)

// LaneToPriority maps a lane name to Asynq priority (lower = higher).
// Per spec §7.2: fast=5 (lowest prio), ops=3, slow=1 (highest prio).
// We INVERT the intuition because Asynq uses 1 as highest; slow lane
// (Profile B / SDLC) needs the fastest pickup.
func LaneToPriority(lane string) int {
	switch lane {
	case "slow":
		return 1
	case "ops":
		return 3
	case "fast":
		return 5
	default:
		return 5 // fallback to fast-lane priority
	}
}

// DispatchTask is the payload sent to the Asynq worker.
// Mirrors the spec §6 dispatch contract (subset — full impl is in F6).
type DispatchTask struct {
	WorkspaceID string         `json:"workspace_id"`
	PrincipalID string         `json:"principal_id"`
	RunID       string         `json:"run_id"`
	Lane        string         `json:"lane"` // "fast" | "ops" | "slow"
	Prompt      string         `json:"prompt"`
	Context     map[string]any `json:"context,omitempty"`
}

// TypeName is the Asynq task type discriminator.
const TypeName = "dispatch:run"

// Scheduler wraps Asynq Client + Inspector.
type Scheduler struct {
	client *asynq.Client
}

// New creates a Scheduler connected to the given Redis address.
func New(redisAddr string) (*Scheduler, error) {
	c := asynq.NewClient(asynq.RedisClientOpt{Addr: redisAddr})
	// Eager ping: if Redis isn't up, fail fast.
	if err := Ping(c); err != nil {
		return nil, fmt.Errorf("redis ping: %w", err)
	}
	return &Scheduler{client: c}, nil
}

// NewSchedulerForTest is a test-only constructor that takes an
// asynq.RedisClientOpt (e.g. from asynqtest).
func NewSchedulerForTest(opt asynq.RedisClientOpt) *Scheduler {
	return &Scheduler{client: asynq.NewClient(opt)}
}

// Ping checks Redis connectivity by issuing a PING command against
// the underlying connection. Adapted from the brief's original
// `GetQueueInfo("default")` probe — `Client.Ping` exists in asynq v0.26
// and works without any queue being registered.
func Ping(c *asynq.Client) error {
	return c.Ping()
}

// Enqueue submits a DispatchTask with the appropriate priority and
// idempotency key (RunID). Duplicate RunIDs are rejected.
func (s *Scheduler) Enqueue(_ context.Context, t DispatchTask) (string, error) {
	if t.RunID == "" {
		return "", errors.New("RunID required")
	}
	payload, err := json.Marshal(t)
	if err != nil {
		return "", fmt.Errorf("marshal: %w", err)
	}
	job := asynq.NewTask(TypeName, payload,
		asynq.Queue(LaneToPriorityQueueName(t.Lane)),
		asynq.TaskID(t.RunID),
		asynq.MaxRetry(3),
	)
	info, err := s.client.Enqueue(job)
	if err != nil {
		return "", err
	}
	return info.ID, nil
}

// LaneToPriorityQueueName maps lane → Asynq queue name.
// We use separate queues per lane so each has its own worker pool.
func LaneToPriorityQueueName(lane string) string {
	switch lane {
	case "slow":
		return "slow"
	case "ops":
		return "ops"
	case "fast":
		return "fast"
	default:
		return "fast"
	}
}
