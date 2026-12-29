package main

import (
	"context"
	"database/sql"
	"log"
	"time"

	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/queue"
)

// wireOutboxDispatcher starts the F19 ws_change_outbox poller (SKIP LOCKED)
// when AEGIS_PG_DSN and Redis are configured.
func wireOutboxDispatcher(ctx context.Context, dsn string, sharedDB *sql.DB, redisAddr string, store automation.AutomationStore, locker automation.OccurrenceLocker, guard func(queue.Enqueuer) queue.Enqueuer) func() {
	if (dsn == "" && sharedDB == nil) || store == nil {
		return func() {}
	}
	var obStore *automation.PostgresOutboxStore
	var err error
	if sharedDB != nil {
		obStore = automation.NewPostgresOutboxStoreWithDB(sharedDB)
	} else {
		obStore, err = automation.NewPostgresOutboxStore(ctx, dsn)
	}
	if err != nil {
		log.Printf("gatewayd: WARNING outbox store unavailable (%v) - db_change trigger disabled", err)
		return func() {}
	}
	q, err := queue.New(redisAddr)
	if err != nil {
		_ = obStore.Close()
		log.Printf("gatewayd: WARNING outbox queue unavailable (%v) - db_change trigger disabled", err)
		return func() {}
	}
	disp := &automation.OutboxDispatcher{
		Outbox: obStore,
		Store:  store,
		Enq:    guard(q),
		Locker: locker,
	}
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(10 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case now := <-t.C:
				if _, terr := disp.Tick(context.Background(), now); terr != nil {
					log.Printf("gatewayd: outbox tick: %v", terr)
				}
			}
		}
	}()
	log.Printf("gatewayd: F19 ws_change_outbox dispatcher wired (10s tick, SKIP LOCKED)")
	return func() {
		close(done)
		_ = obStore.Close()
	}
}
