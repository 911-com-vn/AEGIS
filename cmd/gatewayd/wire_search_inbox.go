package main

import (
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
)

func registerSearchAndInboxRoutes(api fiber.Router, pool *pgxpool.Pool) {
	if api == nil || pool == nil {
		return
	}
	router.RegisterSearchAndInboxRoutes(api, router.NewPGSearchInboxProvider(pool))
}
