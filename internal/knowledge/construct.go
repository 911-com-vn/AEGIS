package knowledge

import (
	"context"
	"log"
	"os"
	"strings"
	"time"
)

const (
	defaultGeminiEmbedURL   = "https://generativelanguage.googleapis.com/v1beta/openai"
	defaultGeminiEmbedModel = "gemini-embedding-001"
)

// resolveEmbedConfigFromEnv returns the embedding endpoint config. Explicit
// AEGIS_EMBED_* variables always win; otherwise, when AEGIS_GEMINI_API_KEY (or
// GEMINI_API_KEY) is present and AEGIS_EMBED_AUTO_GEMINI != "0", AEGIS
// automatically activates Block 5 Knowledge Grounding via Gemini's
// OpenAI-compatible embeddings endpoint (gemini-embedding-001 @ 1536 dims).
func resolveEmbedConfigFromEnv() (baseURL, model, apiKey string) {
	baseURL = strings.TrimSpace(os.Getenv("AEGIS_EMBED_URL"))
	model = strings.TrimSpace(os.Getenv("AEGIS_EMBED_MODEL"))
	apiKey = strings.TrimSpace(os.Getenv("AEGIS_EMBED_API_KEY"))
	if baseURL != "" {
		return baseURL, model, apiKey
	}
	if strings.TrimSpace(os.Getenv("AEGIS_EMBED_AUTO_GEMINI")) == "0" {
		return "", "", ""
	}
	gemKey := strings.TrimSpace(os.Getenv("AEGIS_GEMINI_API_KEY"))
	if gemKey == "" {
		gemKey = strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
	}
	if gemKey == "" {
		return "", "", ""
	}
	if model == "" {
		model = defaultGeminiEmbedModel
	}
	return defaultGeminiEmbedURL, model, gemKey
}

// NewFromEnv builds the provider. It needs a database (AEGIS_PG_DSN) and an
// embedding endpoint (AEGIS_EMBED_URL, AEGIS_EMBED_MODEL, AEGIS_EMBED_API_KEY,
// or auto-fallback to AEGIS_GEMINI_API_KEY). Without an endpoint knowledge is
// off: hash vectors would put arbitrary records in front of the agent.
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
	baseURL, model, apiKey := resolveEmbedConfigFromEnv()
	embed, err := NewHTTPEmbedder(baseURL, model, apiKey)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	p, err := NewPgProvider(ctx, dsn, embed)
	if err == nil {
		log.Printf("aegis-knowledge: retrieval ON (model=%s, dim=%d)", model, embedDim)
	}
	return p, err
}
