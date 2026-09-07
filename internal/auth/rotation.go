package auth

import (
	"context"
	"log"
	"sync"
	"time"
)

var (
	refreshMu   sync.Mutex
	refreshStop chan struct{}
	refreshDone chan struct{}
)

func StartPeriodicRefresh(fn func() error, interval time.Duration, parent context.Context) {
	refreshMu.Lock()
	defer refreshMu.Unlock()
	refreshStop = make(chan struct{})
	refreshDone = make(chan struct{})
	go func() {
		defer close(refreshDone)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-refreshStop:
				return
			case <-t.C:
				if err := fn(); err != nil {
					log.Printf("auth: periodic refresh failed: %v", err)
				}
			case <-parent.Done():
				return
			}
		}
	}()
}

func StopPeriodicRefresh() {
	refreshMu.Lock()
	defer refreshMu.Unlock()
	if refreshStop != nil {
		close(refreshStop)
		<-refreshDone
		refreshStop = nil
	}
}
