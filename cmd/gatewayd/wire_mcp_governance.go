package main

import (
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
)

// registerMCPGovernanceRoutes mounts risk-classified MCP tool policies,
// revocable trust rules, payload asset paging (read_tool_result), and the
// built-in MCP smoke fixture (Paperclip Wave 3).
func registerMCPGovernanceRoutes(api fiber.Router, ledger audit.Ledger) {
	if api == nil {
		return
	}
	router.RegisterMCPGovernanceRoutes(
		api,
		router.NewMCPGovernanceStore(),
		router.NewMCPPayloadStore(),
		ledger,
	)
}
