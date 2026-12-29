package main

import (
	"context"
	"log"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/factory/lessons"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/memory"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
)

// registerMemoryRoutes mounts Wave Mem-1 & Mem-2 endpoints backed by Postgres
// when pool != nil, or an in-memory fallback in standalone mode.
func registerMemoryRoutes(api fiber.Router, pool *pgxpool.Pool, ledger audit.Ledger) {
	if api == nil {
		return
	}
	var st memory.Store
	var sSt memory.SessionStore
	if pool != nil {
		st = memory.NewPostgresStore(pool)
		sSt = memory.NewPostgresSessionStore(pool)
	} else {
		st = memory.NewMemoryFallbackStore()
		sSt = memory.NewMemorySessionStore()
	}
	router.DispatchMemoryHook = func(ctx context.Context, workspaceID, userID string) string {
		return memoryBlock(ctx, st, memory.HydrateRequest{WorkspaceID: workspaceID, UserID: userID})
	}
	router.RegisterMemoryControlPlaneRoutes(api, st, ledger)
	router.RegisterMemorySessionRoutes(api, sSt, ledger)
}

// memoryBlock is help: without it the run still starts.
func memoryBlock(ctx context.Context, st memory.Store, req memory.HydrateRequest) string {
	text, err := memory.ForRun(ctx, st, req)
	if err != nil {
		log.Printf("gatewayd: memory for a run in %s: %v", req.WorkspaceID, err)
	}
	return text
}

// memoryForItem is workitem.Config.Memory. What a factory makes is read by
// everybody, so the personal memory of whoever asked for the work stays out.
func memoryForItem(pool *pgxpool.Pool) func(context.Context, workitem.WorkItem, bool) string {
	st := memory.NewPostgresStore(pool)
	return func(ctx context.Context, wi workitem.WorkItem, blind bool) string {
		return memoryBlock(ctx, st, memory.HydrateRequest{WorkspaceID: wi.WorkspaceID, FactoryID: wi.FactoryID, WorkItemID: wi.ID, BlindReview: blind})
	}
}

// curate tidies what was learned. It is part of the retention job, and a second
// run changes nothing.
func curate(ctx context.Context, pool *pgxpool.Pool, now time.Time) {
	for name, tidy := range map[string]func(context.Context, time.Time) (memory.Curated, error){
		"lessons": (&lessons.PostgresStore{Pool: pool}).Curate, "memory": memory.NewPostgresStore(pool).Curate,
	} {
		done, err := tidy(ctx, now)
		if err != nil {
			log.Printf("gatewayd: curating %s: %v", name, err)
		} else if done != (memory.Curated{}) {
			log.Printf("gatewayd: curated %s: %d merged, %d retired, %d proposals to a person changed", name, done.Merged, done.Retired, done.Proposed)
		}
	}
}
