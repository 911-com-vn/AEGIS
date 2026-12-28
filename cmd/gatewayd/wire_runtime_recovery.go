package main

import (
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
)

func registerRuntimeRecoveryRoutes(api fiber.Router, ledger audit.Ledger) {
	if api == nil {
		return
	}
	router.RegisterRuntimeRecoveryRoutes(api, workitem.NewDependencyGraph(), ledger)
}
