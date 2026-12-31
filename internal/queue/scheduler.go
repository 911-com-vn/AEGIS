// Package queue wraps Asynq for the Gateway's three-lane priority system.
package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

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
	TaskID      string         `json:"task_id"`
	TenantID    string         `json:"tenant_id"`
	RunID       string         `json:"run_id"`
	Lane        string         `json:"lane"` // "fast" | "ops" | "slow"
	Prompt      string         `json:"prompt"`
	// Engine (optiona): which coding agent to run — "claude" | "codex" |
	// "agy". Empty default is resolved by the daemon (env AEGIS_ENGINE,
	// then "claude").
	Engine  string         `json:"engine,omitempty"`
	SessionID string       `json:"session_id,omitempty"`
	Context map[string]any `json:"context,omitempty"`
	DeptID    string       `json:"dept_id,omitempty"`
	// F17 §8.1: worker/runtime selectors resolved by the F17 WorkerResolver.
	Profile      string   `json:"profile,omitempty"`
	Model        string   `json:"model,omitempty"`
	ReasoningLevel string `json:"reasoning_level,omitempty"`
	// Isolation tiers (W13): container | gvisor | microvm. Never downgraded.
	Isolation string `json:"isolation,omitempty"`
	// EgressBroker (W14): container receives no real credential, only the
	// short-lived WorkloadToken + broker endpoint.
	EgressBroker  bool     `json:"egress_broker,omitempty"`
	WorkloadToken string   `json:"workload_token,omitempty"` // short-lived JWT; never log/persist
	// MCPURL and RunToken let the agent call the gateway's MCP tools as this
	// run. They are added when the task is sent to a node, so the token is
	// never in the queue.
	MCPURL   string `json:"mcp_url,omitempty"`
	RunToken string `json:"run_token,omitempty"`
	RunnerLabels  []string `json:"runner_labels,omitempty"`
	// WorkerInvocationID links the dispatch to worker_invocations (F17).
	WorkerInvocationID string `json:"worker_invocation_id,omitempty"`
	// MaxToolCalls sets the dynamic per-run tool-call budget resolved by Gateway
	// (0 = defer to node-daemon default).
	MaxToolCalls int `json:"max_tool_calls,omitempty"`
	// EnqueuedAt is set by Enqueue; waiting for a node is limited from here.
	EnqueuedAt time.Time `json:"enqueued_at,omitzero"`
}

// Enqueuer is the dispatch enqueue surface. *Scheduler implements it.
// RegisterRoutes takes Enqueuer so chaos tests can record without Redis.
type Enqueuer interface {
	Enqueue(ctx context.Context, t DispatchTask) (string, error)
}

// TypeName is the Asynq task type discriminator.
const TypeName = "dispatch:run"

// Scheduler wraps an Asynq Client.
//
// It has NO Inspector. This comment used to claim one, and F9.1 D6 needs queue
// depth, so an implementer would have looked here and found nothing. Build one
// with asynq.NewInspector(...) at the call site: it is deliberately not a field
// of this struct because it needs its own Close().
type Scheduler struct {
	client *asynq.Client
}

// ParseRedisConnOpt converts an AEGIS_REDIS_ADDR value ("host:port" or a
// redis:// / rediss:// URI carrying credentials) into an asynq.RedisConnOpt.
func ParseRedisConnOpt(redisAddr string) (asynq.RedisConnOpt, error) {
	addr := strings.TrimSpace(redisAddr)
	if addr == "" {
		return nil, errors.New("empty redis address")
	}
	if strings.Contains(addr, "://") {
		return asynq.ParseRedisURI(addr)
	}
	return asynq.RedisClientOpt{Addr: addr}, nil
}

// New creates a Scheduler for the given Redis address without opening a
// connection. Connectivity is checked lazily on Enqueue or explicitly via
// Scheduler.Ping, so an unavailable Redis instance cannot block Gateway startup.
func New(redisAddr string) (*Scheduler, error) {
	opt, err := ParseRedisConnOpt(redisAddr)
	if err != nil {
		return nil, fmt.Errorf("queue/redis: %w", err)
	}
	c := asynq.NewClient(opt)
	return &Scheduler{client: c}, nil
}

// NewSchedulerForTest is a test-only constructor that takes an
// asynq.RedisClientOpt (e.g. from asynqtest).
func NewSchedulerForTest(opt asynq.RedisClientOpt) *Scheduler {
	return &Scheduler{client: asynq.NewClient(opt)}
}

// Ping checks Redis connectivity while honoring context cancellation. Asynq's
// Client.Ping does not accept a context, so run it asynchronously and return as
// soon as either the probe completes or ctx is canceled.
func (s *Scheduler) Ping(ctx context.Context) error {
	if s == nil || s.client == nil {
		return errors.New("scheduler not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	errCh := make(chan error, 1)
	go func() { errCh <- s.client.Ping() }()
	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Ping checks Redis connectivity by issuing a PING command against
// the underlying connection. It is kept as a compatibility helper for callers
// that already own an Asynq client; new Scheduler callers should use its method.
func Ping(c *asynq.Client) error {
	return c.Ping()
}

// Enqueue submits a DispatchTask with the appropriate priority and
// idempotency key (RunID). Duplicate RunIDs are rejected.
func (s *Scheduler) Enqueue(_ context.Context, t DispatchTask) (string, error) {
	if t.RunID == "" {
		return "", errors.New("RunID required")
	}
	if t.EnqueuedAt.IsZero() {
		t.EnqueuedAt = time.Now().UTC()
	}
	payload, err := json.Marshal(t)
	if err != nil {
		return "", fmt.Errorf("marshal: %w", err)
	}
	job := asynq.NewTask(TypeName, payload,
		asynq.Queue(LaneDeptQueue(t.Lane, t.DeptID)),
		asynq.TaskID(t.RunID),
		// One more than settle allows: asynq drops a task that has used up its
		// retries even when it is only waiting for a node.
		asynq.MaxRetry(maxFailures+1),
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

var reDeptID = regexp.MustCompile(`^dpt_[a-z0-9_]+$`)

// LaneDeptQueue is the F9.1 Asynq queue name {lane}:{dept}.
func LaneDeptQueue(lane, dept string) string {
	switch lane {
	case "slow", "ops", "fast":
	default:
		lane = "fast"
	}
	if !reDeptID.MatchString(dept) {
		dept = "dpt_default"
	}
	return lane + ":" + dept
}
