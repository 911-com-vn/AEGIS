package automation

import (
	"context"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/queue"
)

type fakeEnqueuer struct {
	tasks []queue.DispatchTask
}

func (f *fakeEnqueuer) Enqueue(_ context.Context, t queue.DispatchTask) (string, error) {
	f.tasks = append(f.tasks, t)
	return "task_" + t.RunID, nil
}

func newRunID() string {
	return time.Now().Format("20060102150405.000000000")
}

func intervalAutomation(id string, every int, enabled bool) Automation {
	return Automation{
		ID: id, WorkspaceID: "ws_a", Enabled: enabled,
		Trigger:  Trigger{Kind: TriggerInterval, IntervalSeconds: every},
		Template: TaskTemplate{WorkspaceID: "ws_a", PrincipalID: "usr_auto", Prompt: "hello"},
	}
}

func TestDueForFire(t *testing.T) {
	now := time.Now()
	never := intervalAutomation("a1", 60, true)
	if !DueForFire(never, now) {
		t.Fatalf("never-fired automation must be due")
	}
	just := intervalAutomation("a2", 60, true)
	just.LastFiredAt = now.Add(-10 * time.Second)
	if DueForFire(just, now) {
		t.Fatalf("automation fired 10s ago with 60s interval must NOT be due")
	}
	elapsed := intervalAutomation("a3", 60, true)
	elapsed.LastFiredAt = now.Add(-2 * time.Hour)
	if !DueForFire(elapsed, now) {
		t.Fatalf("automation fired 2h ago with 60s interval must be due")
	}
	disabled := intervalAutomation("a4", 60, false)
	if DueForFire(disabled, now) {
		t.Fatalf("disabled automation must never be due")
	}
	noTrigger := Automation{Enabled: true, Trigger: Trigger{Kind: TriggerWebhook}}
	if DueForFire(noTrigger, now) {
		t.Fatalf("non-interval triggers are not tick-scheduled")
	}
}

func TestTickFiresDueOncePerOccurrence(t *testing.T) {
	store := NewInMemoryAutomationStore()
	enq := &fakeEnqueuer{}
	due := intervalAutomation("a_due", 60, true)
	late := intervalAutomation("a_late", 60, true)
	late.LastFiredAt = time.Now().Add(-10 * time.Second) // not due
	off := intervalAutomation("a_off", 60, false)
	ctx := context.Background()
	for _, a := range []Automation{due, late, off} {
		_ = store.Create(ctx, a)
	}
	now := time.Now()
	n, err := Tick(ctx, store, enq, nil, newRunID, now)
	if err != nil {
		t.Fatalf("tick: %v", err)
	}
	if n != 1 || len(enq.tasks) != 1 {
		t.Fatalf("tick must fire exactly the due automation, got %d enqueued", len(enq.tasks))
	}
	task := enq.tasks[0]
	if task.TaskID != "auto:a_due" || task.WorkspaceID != "ws_a" || task.Prompt != "hello" {
		t.Fatalf("dispatch task template mismatch: %+v", task)
	}
	// Same occurrence bucket: a second tick must be a no-op.
	n2, err := Tick(ctx, store, enq, nil, newRunID, now.Add(5*time.Second))
	if err != nil {
		t.Fatalf("second tick: %v", err)
	}
	if n2 != 0 || len(enq.tasks) != 1 {
		t.Fatalf("occurrence idempotency broken: fired %d more", n2)
	}
}

func TestFireOnceHonoursEnabledAndOccurrence(t *testing.T) {
	store := NewInMemoryAutomationStore()
	enq := &fakeEnqueuer{}
	ctx := context.Background()
	a := intervalAutomation("a_fire", 3600, true)
	_ = store.Create(ctx, a)
	// Anchor inside the 1h bucket so now+1m never crosses the occurrence boundary.
	now := time.Unix((time.Now().Unix()/3600)*3600+60, 0)
	n, err := FireOnce(ctx, store, enq, nil, "a_fire", newRunID, now)
	if err != nil || n != 1 {
		t.Fatalf("fire once: n=%d err=%v", n, err)
	}
	n2, err := FireOnce(ctx, store, enq, nil, "a_fire", newRunID, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("second fire: %v", err)
	}
	if n2 != 0 {
		t.Fatalf("second fire inside the same interval must be a no-op, got %d", n2)
	}
	_ = store.SetEnabled(ctx, "a_fire", false)
	if _, err := FireOnce(ctx, store, enq, nil, "a_fire", newRunID, now); err == nil {
		t.Fatalf("firing a disabled automation must be refused")
	}
}

// F13 full pass: two gateway instances tick the same automation on their own
// stores; the shared occurrence lock lets exactly ONE of them fire.
type countingLocker struct {
	claimed map[string]int
}

func (l *countingLocker) Acquire(_ context.Context, key string, _ time.Duration) (bool, error) {
	l.claimed[key]++
	return l.claimed[key] == 1, nil
}

func TestTwoInstancesShareOneLock(t *testing.T) {
	lock := &countingLocker{claimed: map[string]int{}}
	enq := &fakeEnqueuer{}
	ctx := context.Background()
	now := time.Now()
	// Two gateways: separate stores, identical automation, ONE shared lock.
	storeA := NewInMemoryAutomationStore()
	_ = storeA.Create(ctx, intervalAutomation("a_shared", 60, true))
	storeB := NewInMemoryAutomationStore()
	_ = storeB.Create(ctx, intervalAutomation("a_shared", 60, true))
	nA, err := Tick(ctx, storeA, enq, lock, newRunID, now)
	if err != nil {
		t.Fatalf("instance A tick: %v", err)
	}
	nB, err := Tick(ctx, storeB, enq, lock, newRunID, now)
	if err != nil {
		t.Fatalf("instance B tick: %v", err)
	}
	if nA != 1 || nB != 0 || len(enq.tasks) != 1 {
		t.Fatalf("double-fire across instances: A=%d B=%d tasks=%d", nA, nB, len(enq.tasks))
	}
}
