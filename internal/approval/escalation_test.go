package approval

import (
	"context"
	"testing"
	"time"
)

// T+0 (just created): remains at reminder (waiting for 1h reminder / 4h boundary).
func TestEscalationInitial(t *testing.T) {
	e := NewEscalationEngine(nil, nil)
	base := time.Now()
	next := e.NextStage(context.Background(), base, StageReminder, base)
	if next != StageReminder {
		t.Errorf("T+0: got %v want %v", next, StageReminder)
	}
}

// T+30min: still well before 4h → remains reminder.
func TestEscalationBelowFirstThreshold(t *testing.T) {
	e := NewEscalationEngine(nil, nil)
	base := time.Now()
	next := e.NextStage(context.Background(), base, StageReminder, base.Add(30*time.Minute))
	if next != StageReminder {
		t.Errorf("T+30m: got %v want %v", next, StageReminder)
	}
}

// T+4h: reminder → manager.
func TestEscalationReminderToManager(t *testing.T) {
	e := NewEscalationEngine(nil, nil)
	base := time.Now()
	next := e.NextStage(context.Background(), base, StageReminder, base.Add(4*time.Hour))
	if next != StageManager {
		t.Errorf("T+4h: got %v want %v", next, StageManager)
	}
}

// T+5h: still at manager (not yet 24h).
func TestEscalationManagerBeforeDeny(t *testing.T) {
	e := NewEscalationEngine(nil, nil)
	base := time.Now()
	next := e.NextStage(context.Background(), base, StageManager, base.Add(5*time.Hour))
	if next != StageManager {
		t.Errorf("T+5h manager: got %v want %v", next, StageManager)
	}
}

// T+24h: reminder → auto_deny (terminal).
func TestEscalationReminderToAutoDeny(t *testing.T) {
	e := NewEscalationEngine(nil, nil)
	base := time.Now()
	next := e.NextStage(context.Background(), base, StageReminder, base.Add(24*time.Hour))
	if next != StageAutoDeny {
		t.Errorf("T+24h reminder: got %v want %v", next, StageAutoDeny)
	}
}

// T+24h: manager → auto_deny.
func TestEscalationManagerToAutoDeny(t *testing.T) {
	e := NewEscalationEngine(nil, nil)
	base := time.Now()
	next := e.NextStage(context.Background(), base, StageManager, base.Add(24*time.Hour))
	if next != StageAutoDeny {
		t.Errorf("T+24h manager: got %v want %v", next, StageAutoDeny)
	}
}

// T+100h: auto_deny is terminal — never advances.
func TestEscalationTerminal(t *testing.T) {
	e := NewEscalationEngine(nil, nil)
	base := time.Now()
	next := e.NextStage(context.Background(), base, StageAutoDeny, base.Add(100*time.Hour))
	if next != StageAutoDeny {
		t.Errorf("terminal: got %v want %v", next, StageAutoDeny)
	}
}

// Clock skew: now < base → elapsed clamped to 0 → remains at current stage.
func TestEscalationClockBackwards(t *testing.T) {
	e := NewEscalationEngine(nil, nil)
	base := time.Now()
	now := base.Add(-1 * time.Hour)
	next := e.NextStage(context.Background(), base, StageReminder, now)
	if next != StageReminder {
		t.Errorf("clock-back: got %v want %v", next, StageReminder)
	}
}
