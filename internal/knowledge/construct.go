package knowledge

import (
	"context"
	"log"
	"os"
	"time"
)

// NewFromEnv builds the provider. It needs a database (AEGIS_PG_DSN) and an
// embedding endpoint (AEGIS_EMBED_URL, AEGIS_EMBED_MODEL, AEGIS_EMBED_API_KEY).
// Without the endpoint knowledge is off: hash vectors would put arbitrary
// records in front of the agent as if they were relevant.
func NewFromEnv() Provider {
	var inner Provider = Noop{}
	if dsn := os.Getenv("AEGIS_PG_DSN"); dsn != "" && !knowledgeOff() {
		p, err := pgFromEnv(dsn)
		if err != nil {
			log.Printf("aegis-knowledge: retrieval off: %v", err)
		} else {
			inner = p
		}
	}
	return NewGuarded(inner, nil)
}

func pgFromEnv(dsn string) (*PgProvider, error) {
	embed, err := NewHTTPEmbedder(os.Getenv("AEGIS_EMBED_URL"), os.Getenv("AEGIS_EMBED_MODEL"), os.Getenv("AEGIS_EMBED_API_KEY"))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return NewPgProvider(ctx, dsn, embed)
}
