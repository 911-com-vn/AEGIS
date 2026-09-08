package knowledge

import (
	"context"
	"log"
	"os"
	"time"
)

func NewFromEnv() Provider {
	var inner Provider = Noop{}
	if dsn := os.Getenv("AEGIS_PG_DSN"); dsn != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		p, err := NewPgProvider(ctx, dsn, HashEmbedder{})
		cancel()
		if err != nil {
			log.Printf("aegis-knowledge: pg init failed: %v (using Noop)", err)
		} else {
			inner = p
		}
	}
	return NewGuarded(inner, nil)
}
