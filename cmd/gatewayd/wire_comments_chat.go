package main

import (
	"context"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
)

// registerCommentsAndChatRoutes mounts inline artifact passage comments and
// standing Agent Chat -> Work Item handoff endpoints (Paperclip Wave 5).
func registerCommentsAndChatRoutes(api fiber.Router, wiSvc *workitem.Service, ledger audit.Ledger) {
	if api == nil {
		return
	}
	var handoff router.ChatHandoffFunc
	if wiSvc != nil {
		handoff = func(ctx context.Context, thread router.AgentChatThread, transcript string, actor auth.Principal) (string, error) {
			wi, _, err := wiSvc.Create(ctx, workitem.CreateInput{
				FactoryID: thread.FactoryID,
				Title:     thread.Title,
				Body:      transcript,
				BudgetUSD: 5.0,
				CreatedBy: actor.ID,
			})
			if err != nil {
				return "", err
			}
			return wi.ID, nil
		}
	}
	router.RegisterArtifactCommentsAndChatRoutes(api, router.NewCommentsAndChatStore(), handoff, ledger)
}
