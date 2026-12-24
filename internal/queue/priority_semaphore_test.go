package queue

import (
	"context"
	"testing"
)

func TestPrioritySemaphore(t *testing.T) {
	sem := NewPrioritySemaphore(1)
	if err := sem.Acquire(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	sem.Release()
	if err := sem.Acquire(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	sem.Release()
}
