package budget

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestTaskBudgetAllowsSpendBelowLimit(t *testing.T) {
	tb := NewInMemoryTaskBudget()
	tb.SetLimit("task_1", 1000)
	if err := tb.TryCharge(context.Background(), "task_1", 500); err != nil {
		t.Errorf("500: %v", err)
	}
	if got := tb.Spent("task_1"); got != 500 {
		t.Errorf("spent: got %d want 500", got)
	}
}

func TestTaskBudgetBlocksAt100Percent(t *testing.T) {
	tb := NewInMemoryTaskBudget()
	tb.SetLimit("task_2", 100)
	_ = tb.TryCharge(context.Background(), "task_2", 80) // 80% warning
	err := tb.TryCharge(context.Background(), "task_2", 21)
	if !errors.Is(err, ErrBudgetExceeded) {
		t.Errorf("got %v want ErrBudgetExceeded", err)
	}
}

func TestTaskBudget80PercentWarning(t *testing.T) {
	tb := NewInMemoryTaskBudget()
	tb.SetLimit("task_3", 100)
	warn := make(chan string, 1)
	tb.OnWarn(func(taskID string, _ int) { warn <- taskID })
	if err := tb.TryCharge(context.Background(), "task_3", 80); err != nil {
		t.Fatalf("80: %v", err)
	}
	select {
	case got := <-warn:
		if got != "task_3" {
			t.Errorf("warn got %s want task_3", got)
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("warn not invoked at 80%")
	}
}

func TestTaskBudgetConcurrent(t *testing.T) {
	tb := NewInMemoryTaskBudget()
	tb.SetLimit("concurrent", 100)
	var wg sync.WaitGroup
	successes := 0
	var mu sync.Mutex
	for i := 0; i < 200; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := tb.TryCharge(context.Background(), "concurrent", 5); err == nil {
				mu.Lock()
				successes++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if successes > 20 {
		t.Errorf("charges exceeded limit: got %d, want <= 20", successes)
	}
}

func TestTaskBudgetMissingLimit(t *testing.T) {
	tb := NewInMemoryTaskBudget()
	if err := tb.TryCharge(context.Background(), "no_limit", 10); err == nil {
		t.Fatal("expected error for missing limit")
	}
}

func TestTaskBudgetRejectsNegativeCharge(t *testing.T) {
	tb := NewInMemoryTaskBudget()
	tb.SetLimit("neg", 100)
	if err := tb.TryCharge(context.Background(), "neg", -1); err == nil {
		t.Fatal("expected error for negative charge")
	}
}

func TestTaskBudgetRejectsOverflowCharge(t *testing.T) {
	tb := NewInMemoryTaskBudget()
	tb.SetLimit("overflow", 100)
	if err := tb.TryCharge(context.Background(), "overflow", (1<<30)+1); err == nil {
		t.Fatal("expected error for oversized charge (overflow guard)")
	}
}
