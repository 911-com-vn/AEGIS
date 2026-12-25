package main

import (
	"log"

	gateway "github.com/aegis/aegis/cmd/gateway"
)

// runEventHooks fans one run event out to several independent consumers.
type runEventHooks []func(gateway.RunEvent)

func (h *runEventHooks) add(fn func(gateway.RunEvent)) { *h = append(*h, fn) }

// dispatch calls every hook in registration order. A panic in one is logged and
// does not stop the others or the NATS consumer goroutine.
func (h runEventHooks) dispatch(ev gateway.RunEvent) {
	for _, fn := range h {
		func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("gatewayd: run hook panicked for %s: %v", ev.RunID, r)
				}
			}()
			fn(ev)
		}()
	}
}
