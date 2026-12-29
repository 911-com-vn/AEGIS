package main

import (
	"testing"

	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/router"
)

// The edit route works only for runs that were registered when they were queued.
func TestAQueuedRunCanBeEdited(t *testing.T) {
	previous := router.RunQueuedHook
	t.Cleanup(func() { router.RunQueuedHook = previous })
	prompts := registerStage4Governance(nil, nil, nil, nil, queue.NewSessionSerializer())
	router.RunQueuedHook("run_1", "ws_1", "fix it", "\n\nnotes of the workspace")
	if _, err := prompts.Edit("run_1", "ws_1", "fix it properly"); err != nil {
		t.Fatal(err)
	}
	if got := prompts.ClaimForDispatch("run_1", "fix it\n\nnotes of the workspace"); got != "fix it properly\n\nnotes of the workspace" {
		t.Fatalf("dispatched %q", got)
	}
}
