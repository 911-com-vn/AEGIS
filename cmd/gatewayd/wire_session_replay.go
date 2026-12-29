package main

import (
	"context"
	"fmt"
	"log"
	"slices"
	"time"

	"github.com/aegis/aegis/internal/factory/replay"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/natsconn"
)

// Older runs than these are not read: the history is bounded anyway.
const replayedRuns = 5

// newSessionHistory is workitem.Config.SessionHistory. Without it, or when the
// events cannot be read, the run still starts.
func newSessionHistory(natsURL string) func(context.Context, string, []workitem.StageRun) string {
	if natsURL == "" {
		return nil
	}
	conn, err := natsconn.Connect(natsURL, "session replay")
	if err != nil {
		log.Printf("gatewayd: session replay is off: %v", err)
		return nil
	}
	reader := replay.Reader{Conn: conn}
	return func(ctx context.Context, workspaceID string, earlier []workitem.StageRun) string {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if len(earlier) > replayedRuns {
			earlier = earlier[len(earlier)-replayedRuns:]
		}
		var runs []replay.Run
		// The newest first: they matter most if the time runs out.
		for _, sr := range slices.Backward(earlier) {
			events, err := reader.Events(ctx, workspaceID, sr.RunID)
			if err != nil {
				log.Printf("gatewayd: session replay, run %s: %v", sr.RunID, err)
			}
			runs = append(runs, replay.Run{Title: fmt.Sprintf("stage %s, attempt %d", sr.Stage, sr.Attempt), Events: events, Cut: err != nil})
			if ctx.Err() != nil {
				break
			}
		}
		slices.Reverse(runs)
		return replay.Render(runs)
	}
}
