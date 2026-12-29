package main

import (
	"os"

	"github.com/aegis/aegis/internal/factory/externalagent"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
)

// registerExternalAgents mounts BYOA External Agents (DF-11..DF-13).
// Disabled by default; set AEGIS_EXTERNAL_AGENTS_ENABLED=1 to admit new runs
// and AEGIS_EXTERNAL_AGENTS_DRAIN_WHILE_DISABLED=1 to drain existing tasks.
func registerExternalAgents(api fiber.Router) *externalagent.Service {
	svc := externalagent.NewService(externalagent.RuntimeFlags{
		Enabled:            os.Getenv("AEGIS_EXTERNAL_AGENTS_ENABLED") == "1",
		DrainWhileDisabled: os.Getenv("AEGIS_EXTERNAL_AGENTS_DRAIN_WHILE_DISABLED") == "1",
	})
	router.RegisterExternalAgentRoutes(api, svc)
	return svc
}
