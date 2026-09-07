package gateway

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/queue"
	"github.com/hibiken/asynq"
)

// testRedisAddr is the address of the Redis instance used for integration
// tests. We use a dedicated ephemeral port (16379) so we don't collide
// with the user's local Redis (which may be auth-protected on 6379) or
// with other concurrent test runs.
const testRedisAddr = "127.0.0.1:16379"

// newTestRedisOpt returns an asynq.RedisClientOpt pointing at the test
// Redis. It returns (false) if Redis is not reachable so callers can
// skip integration assertions cleanly.
func newTestRedisOpt(t *testing.T) (asynq.RedisClientOpt, bool) {
	t.Helper()
	addr := testRedisAddr
	if env := os.Getenv("AEGIS_TEST_REDIS_ADDR"); env != "" {
		addr = env
	}
	conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
	if err != nil {
		t.Skipf("redis not reachable at %s: %v", addr, err)
		return asynq.RedisClientOpt{}, false
	}
	_ = conn.Close()
	return asynq.RedisClientOpt{Addr: addr}, true
}

// flushTestRedis wipes the test DB before the run so TaskID-based
// uniqueness assertions are repeatable. We use a tiny raw TCP write of
// "FLUSHDB\r\nQUIT\r\n" rather than pulling in a redis client just for
// tests.
func flushTestRedis(t *testing.T, addr string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 500*time.Millisecond)
	if err != nil {
		t.Fatalf("redis dial: %v", err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("*1\r\n$7\r\nFLUSHDB\r\n*1\r\n$4\r\nQUIT\r\n")); err != nil {
		t.Fatalf("redis write: %v", err)
	}
}

func TestSchedulerEnqueue(t *testing.T) {
	opt, ok := newTestRedisOpt(t)
	if !ok {
		return
	}
	flushTestRedis(t, opt.Addr)
	t.Cleanup(func() { flushTestRedis(t, opt.Addr) })

	sched := queue.NewSchedulerForTest(opt)

	task := queue.DispatchTask{
		WorkspaceID: "ws_test",
		PrincipalID: "usr_dispatcher",
		RunID:       "run_test",
		Lane:        "ops",
		Prompt:      "run report",
	}
	enq, err := sched.Enqueue(context.Background(), task)
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	if enq == "" {
		t.Fatal("expected non-empty enqueue ID")
	}
}

func TestSchedulerEnqueueRejectsDuplicate(t *testing.T) {
	opt, ok := newTestRedisOpt(t)
	if !ok {
		return
	}
	flushTestRedis(t, opt.Addr)
	t.Cleanup(func() { flushTestRedis(t, opt.Addr) })

	sched := queue.NewSchedulerForTest(opt)
	ctx := context.Background()
	task := queue.DispatchTask{
		WorkspaceID: "ws_dup",
		PrincipalID: "usr_x",
		RunID:       "run_dup",
		Lane:        "fast",
	}
	if _, err := sched.Enqueue(ctx, task); err != nil {
		t.Fatalf("first enqueue: %v", err)
	}
	// Second enqueue with same RunID must fail (uniqueness).
	if _, err := sched.Enqueue(ctx, task); err == nil {
		t.Error("duplicate enqueue: expected error, got nil")
	}
}

func TestSchedulerPriorityMapping(t *testing.T) {
	tests := []struct {
		lane  string
		wantP int // expected Asynq priority (lower = higher priority)
	}{
		{"fast", 5},
		{"ops", 3},
		{"slow", 1},
	}
	for _, tt := range tests {
		got := queue.LaneToPriority(tt.lane)
		if got != tt.wantP {
			t.Errorf("lane %q: priority got %d want %d", tt.lane, got, tt.wantP)
		}
	}
}

// Sanity check: JSON round-trip of DispatchTask.
func TestDispatchTaskJSON(t *testing.T) {
	in := queue.DispatchTask{
		WorkspaceID: "ws_x",
		PrincipalID: "usr_x",
		RunID:       "run_x",
		Lane:        "slow",
		Prompt:      "fix bug",
	}
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out queue.DispatchTask
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if out.WorkspaceID != in.WorkspaceID ||
		out.PrincipalID != in.PrincipalID ||
		out.RunID != in.RunID ||
		out.Lane != in.Lane ||
		out.Prompt != in.Prompt {
		t.Errorf("round-trip mismatch: got %+v want %+v", out, in)
	}
	_ = time.Second // keep time import for future retry tests
}
