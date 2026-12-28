package main

import (
	"github.com/aegis/aegis/internal/factory/worker"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
)

func registerSkillsAndBundleRoutes(api fiber.Router, factories router.SkillFactoryLookup) {
	if api == nil {
		return
	}
	router.RegisterSkillsAndBundleRoutesWithFactory(api, worker.NewSkillStudioStore(), factories)
}
