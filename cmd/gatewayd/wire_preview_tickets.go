package main

import (
	"context"
	"log"

	"github.com/aegis/aegis/internal/router"
)

// wirePreviewTicketStore backs F20.1 preview ticket JTI consumption and
// revocation on Redis when AEGIS_REDIS_ADDR is configured.
func wirePreviewTicketStore(ctx context.Context, redisAddr string) func() {
	if redisAddr == "" {
		return func() {}
	}
	st, err := router.NewRedisPreviewTicketStore(ctx, redisAddr)
	if err != nil {
		log.Printf("gatewayd: WARNING preview ticket redis store unavailable (%v) - using in-memory JTI store", err)
		return func() {}
	}
	router.SetPreviewTicketStore(st)
	log.Printf("gatewayd: F20.1 preview ticket JTI store -> redis")
	return func() { _ = st.Close() }
}
