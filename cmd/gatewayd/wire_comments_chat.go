package main

import (
	"context"
	"errors"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type pgArtifactWorkspaceLookup struct{ pool *pgxpool.Pool }

func (l pgArtifactWorkspaceLookup) ArtifactWorkspace(ctx context.Context, artifactID string) (string, bool, error) {
	var ws string
	err := l.pool.QueryRow(ctx, `SELECT workspace_id FROM artifacts WHERE id = $1`, artifactID).Scan(&ws)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return ws, true, nil
}

// registerCommentsAndChatRoutes mounts inline artifact passage comments and
// standing Agent Chat -> Work Item handoff endpoints (Paperclip Wave 5).
func registerCommentsAndChatRoutes(api fiber.Router, wiSvc *workitem.Service, factories router.SkillFactoryLookup, pool *pgxpool.Pool, ledger audit.Ledger) {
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
	var artLookup router.ArtifactWorkspaceLookup
	if pool != nil {
		artLookup = pgArtifactWorkspaceLookup{pool: pool}
	}
	router.RegisterArtifactCommentsAndChatRoutesWithOwners(api, router.NewCommentsAndChatStore(), handoff, factories, artLookup, ledger)
}
