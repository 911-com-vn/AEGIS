package main

import (
	"context"
	"log"

	gateway "github.com/aegis/aegis/cmd/gateway"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/router"
)

// sessionReleaseObserver frees AG-16 session serialization slots whenever a run
// reaches any terminal event so subsequent runs on the same session_id proceed.
type sessionReleaseObserver struct {
	next     budget.RunObserver
	sessions *queue.SessionSerializer
}

func (o sessionReleaseObserver) Observe(ev budget.RunEvent) {
	if o.next != nil {
		o.next.Observe(ev)
	}
	if o.sessions != nil && budget.IsTerminal(ev.Type) {
		o.sessions.ReleaseRun(ev.RunID)
	}
}

func wrapRunObserverWithSessions(next budget.RunObserver, sessions *queue.SessionSerializer) budget.RunObserver {
	return sessionReleaseObserver{next: next, sessions: sessions}
}

// registerStage4Governance wires AG-16 (pending run prompt edits + session
// serializer cancellation release) and AG-25 (startup MCP route conflict check +
// Factory A2A 1.0 AgentCard route).
func registerStage4Governance(
	app *gateway.App,
	factories router.FactoryStore,
	runs cluster.RunStore,
	ledger audit.Ledger,
	sessions *queue.SessionSerializer,
) *queue.PendingPromptStore {
	prompts := queue.NewPendingPromptStore()
	router.RunQueuedHook = func(runID, workspaceID, prompt, added string) {
		prompts.Register(runID, workspaceID, prompt, added)
	}
	if sessions != nil {
		prevCancel := router.RunCancelledHook
		router.RunCancelledHook = func(ctx context.Context, runID, cancelledBy string) {
			sessions.ReleaseRun(runID)
			if prevCancel != nil {
				prevCancel(ctx, runID, cancelledBy)
			}
		}
	}
	if app != nil {
		router.RegisterPendingRunEditRoute(app.API, runs, prompts, ledger)
		router.RegisterFactoryA2ACardRoute(app.API, factories)
		if err := router.ValidateMCPRoutes(app.App, []string{"/mcp"}); err != nil {
			log.Fatalf("gatewayd: %v", err)
		}
	}
	return prompts
}
