package main

import (
	"context"
	"log"

	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/identity"
	"github.com/aegis/aegis/internal/router"
)

// wirePrincipals connects the persistent Postgres principal registry (0031)
// and capability token store (0006+0008) when AEGIS_PG_DSN is configured,
// hydrating suspended principal IDs immediately at startup so restarts never
// drop active suspensions (PRD §7 P1).
func wirePrincipals(ctx context.Context, dsn string) func() {
	if dsn == "" {
		log.Printf("gatewayd: WARNING AEGIS_PG_DSN is unset - principals & capability tokens are in-memory only")
		return func() {}
	}
	pStore, err := identity.NewPostgresPrincipalStore(ctx, dsn)
	if err != nil {
		log.Printf("gatewayd: WARNING principals pg store unavailable (%v) - falling back to memory", err)
		return func() {}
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
		log.Printf("gatewayd: WARNING list suspended principals: %v", err)
	}

	tStore, err := capability.NewPostgresTokenStore(ctx, dsn)
	if err != nil {
		log.Printf("gatewayd: WARNING capability token pg store unavailable (%v) - falling back to memory", err)
		return func() { _ = pStore.Close() }
	}
	router.SetAdminTokenStore(tStore)
	log.Printf("gatewayd: principals (0031) & capability tokens (0006+0008) wired -> postgres")
	return func() {
		_ = tStore.Close()
		_ = pStore.Close()
	}
}
