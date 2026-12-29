package main

import (
	"log"

	gateway "github.com/aegis/aegis/cmd/gateway"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/router"
)

// registerStage4Governance wires AG-16 (pending run prompt edits + session
// serializer) and AG-25 (startup MCP route conflict check + Factory A2A 1.0
// AgentCard route).
func registerStage4Governance(
	app *gateway.App,
	factories router.FactoryStore,
	runs cluster.RunStore,
	ledger audit.Ledger,
) (*queue.SessionSerializer, *queue.PendingPromptStore) {
	sessions := queue.NewSessionSerializer()
	prompts := queue.NewPendingPromptStore()
	if app != nil {
		router.RegisterPendingRunEditRoute(app.API, runs, prompts, ledger)
		router.RegisterFactoryA2ACardRoute(app.API, factories)
		if err := router.ValidateMCPRoutes(app.App, []string{"/mcp"}); err != nil {
			log.Fatalf("gatewayd: %v", err)
		}
	}
	return sessions, prompts
}
