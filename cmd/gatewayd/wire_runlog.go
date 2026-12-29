package main

import (
	"github.com/jackc/pgx/v5/pgxpool"

	gateway "github.com/aegis/aegis/cmd/gateway"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/router"
	"github.com/aegis/aegis/internal/runlog"
)

// keepRunEvents stores the text of run events from now on. Call it before
// NewApp, which starts reading them. Without a database nothing is kept.
func keepRunEvents(pool *pgxpool.Pool) *runlog.Events {
	if pool == nil {
		return nil
	}
	events := runlog.NewEvents(pool)
	gateway.SetRunEventArchive(events.Add)
	return events
}

func registerToolResults(app *gateway.App, pool *pgxpool.Pool, events *runlog.Events, runs cluster.RunStore) {
	if events == nil {
		return
	}
	router.RegisterToolResultTools(app.MCPRegistry, router.ToolResultDeps{Results: &runlog.Results{Pool: pool}, Events: events, Runs: runs})
}
