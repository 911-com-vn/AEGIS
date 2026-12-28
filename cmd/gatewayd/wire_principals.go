package main

import (
	"context"
	"database/sql"
	"log"

	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/identity"
	"github.com/aegis/aegis/internal/router"
)

// wirePrincipals connects the persistent Postgres principal registry (0031)
// and capability token store (0006+0008) when AEGIS_PG_DSN is configured,
// hydrating suspended principal IDs immediately at startup so restarts never
// drop active suspensions (PRD §7 P1).
func wirePrincipals(ctx context.Context, dsn string, sharedDB *sql.DB) func() {
	if dsn == "" && sharedDB == nil {
		log.Printf("gatewayd: WARNING AEGIS_PG_DSN is unset - principals & capability tokens are in-memory only")
		return func() {}
	}
	var pStore *identity.PostgresPrincipalStore
	var err error
	if sharedDB != nil {
		pStore = identity.NewPostgresPrincipalStoreWithDB(sharedDB)
	} else {
		pStore, err = identity.NewPostgresPrincipalStore(ctx, dsn)
	}
	if err != nil {
		log.Fatalf("gatewayd: AEGIS_PG_DSN is set but principals pg store failed to open: %v", err)
	}
	router.SetAdminPrincipalStore(pStore)
	if suspended, err := pStore.ListSuspendedIDs(ctx); err == nil {
		for _, id := range suspended {
			router.SetPrincipalSuspended(id, true)
		}
		if len(suspended) > 0 {
			log.Printf("gatewayd: hydrated %d suspended principal(s) from postgres", len(suspended))
		}
	} else {
		log.Fatalf("gatewayd: AEGIS_PG_DSN is set but failed to hydrate suspended principals: %v", err)
	}

	var tStore *capability.PostgresTokenStore
	if sharedDB != nil {
		tStore = capability.NewPostgresTokenStoreWithDB(sharedDB)
	} else {
		tStore, err = capability.NewPostgresTokenStore(ctx, dsn)
	}
	if err != nil {
		_ = pStore.Close()
		log.Fatalf("gatewayd: AEGIS_PG_DSN is set but capability token pg store failed to open: %v", err)
	}
	router.SetAdminTokenStore(tStore)
	log.Printf("gatewayd: principals (0031) & capability tokens (0006+0008) wired -> postgres")
	return func() {
		_ = tStore.Close()
		_ = pStore.Close()
	}
}
