package cluster

import (
	"context"
	"errors"
	"sync"
)

// DF-04: SuspendLatch serializes job admission against a pending workspace
// snapshot or sandbox suspension (inspired by Dify suspend_latch.go).
// Invalidation happens under the mutex so an incoming job admission wins over
// an in-flight save; once sealed, late admissions return ErrSandboxSuspending.

var (
	ErrSandboxSuspending = errors.New("sandbox_suspending")
	ErrSuspendBusy       = errors.New("suspend_busy")
)

type SuspendLatch struct {
	mu         sync.Mutex
	starting   int
	cancelSave context.CancelFunc
	fenced     bool
}

// Admit registers a job that is starting and cancels any in-flight save.
// The returned done func is idempotent and must be called once the job is
// durably recorded or abandoned.
func (l *SuspendLatch) Admit() (func(), error) {
	l.mu.Lock()
	if l.fenced {
		l.mu.Unlock()
		return nil, ErrSandboxSuspending
	}
	l.starting++
	cancel := l.cancelSave
	l.cancelSave = nil
	l.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return sync.OnceFunc(func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.starting--
	}), nil
}

// Begin starts a suspension/snapshot attempt only when idle.
func (l *SuspendLatch) Begin(active func() (bool, error), cancel context.CancelFunc) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fenced || l.starting != 0 || l.cancelSave != nil {
		return ErrSuspendBusy
	}
	if active != nil {
		busy, err := active()
		if err != nil {
			return err
		}
		if busy {
			return ErrSuspendBusy
		}
	}
	l.cancelSave = cancel
	return nil
}

// Seal fences future admissions after the snapshot finishes. Returns false if
// a concurrent Admit invalidated this save first.
func (l *SuspendLatch) Seal() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cancelSave == nil {
		return false
	}
	l.cancelSave = nil
	l.fenced = true
	return true
}

// EndSave clears the cancel hook while holding the outer snapshot gate.
func (l *SuspendLatch) EndSave() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cancelSave = nil
}

// Reopen clears the suspension fence when a sandbox resumes or rollback succeeds.
func (l *SuspendLatch) Reopen() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fenced = false
}
