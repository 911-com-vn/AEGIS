package router

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/identity"
)

// authorityChain resolves the N5 chain of a principal from the delegations the
// gateway issued. Only agents act on delegated authority, so a human costs no
// lookup. A failed lookup is logged and yields the principal alone, which is
// what was recorded before chains existed.
func authorityChain(ctx context.Context, id, workspaceID string) []string {
	if id == "" {
		return nil
	}
	if !strings.HasPrefix(id, "agt_") {
		return []string{id}
	}
	chain, err := identity.AuthorityChain(ctx, getAdminTokenStore(), id, workspaceID, time.Now())
	if err != nil {
		log.Printf("router: authority chain of %s: %v", id, err)
	}
	return chain
}
