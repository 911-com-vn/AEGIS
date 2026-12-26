package main

import (
	"slices"
	"testing"

	gateway "github.com/aegis/aegis/cmd/gateway"
)

func TestRunEventHooksRunInOrderAndSurviveAPanic(t *testing.T) {
	var got []string
	var h runEventHooks
	h.add(func(gateway.RunEvent) { got = append(got, "a") })
	h.add(func(gateway.RunEvent) { panic("boom") })
	h.add(func(ev gateway.RunEvent) { got = append(got, ev.RunID) })
	h.dispatch(gateway.RunEvent{RunID: "run_1"})
	if !slices.Equal(got, []string{"a", "run_1"}) {
		t.Fatalf("got %v", got)
	}
}
