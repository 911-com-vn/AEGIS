package main

import (
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
)

func registerChatConnectorAndProbeRoutes(api fiber.Router) {
	if api == nil {
		return
	}
	router.RegisterChatConnectorAndProbeRoutes(api, router.NewConnectorAndProbeStore())
}
