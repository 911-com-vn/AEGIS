package knowledge

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pgvector/pgvector-go"
)

type PgProvider struct {
	pool  *pgxpool.Pool
	embed Embedder
}

func NewPgProvider(ctx context.Context, dsn string, embed Embedder) (*PgProvider, error) {
	if embed == nil {
		return nil, errors.New("knowledge: no embedder")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse dsn: %w", err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("pgx pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping: %w", err)
	}
	return &PgProvider{pool: pool, embed: embed}, nil
}

// NewPgProviderFromPool reuses an existing pgxpool.Pool (DF-06: avoids opening
// a duplicate connection pool inside gatewayd).
func NewPgProviderFromPool(pool *pgxpool.Pool, embed Embedder) (*PgProvider, error) {
	if pool == nil {
		return nil, errors.New("knowledge: nil pool")
	}
	if embed == nil {
		return nil, errors.New("knowledge: no embedder")
	}
	return &PgProvider{pool: pool, embed: embed}, nil
}

// NewFromPoolEnv creates a guarded PgProvider sharing pool when embedding env
// vars (AEGIS_EMBED_URL, AEGIS_EMBED_MODEL, AEGIS_EMBED_API_KEY) are set.
// Returns nil when embedder is not configured or knowledge kill-switch is on.
func NewFromPoolEnv(pool *pgxpool.Pool) *PgProvider {
	if pool == nil || knowledgeOff() {
		return nil
	}
	embed, err := NewHTTPEmbedder(os.Getenv("AEGIS_EMBED_URL"), os.Getenv("AEGIS_EMBED_MODEL"), os.Getenv("AEGIS_EMBED_API_KEY"))
	if err != nil {
		return nil
	}
	p, err := NewPgProviderFromPool(pool, embed)
	if err != nil {
		return nil
	}
	return p
}

func (p *PgProvider) Close() {
	if p != nil && p.pool != nil {
		p.pool.Close()
	}
}

func tokenCount(body string) int {
	n := len([]rune(body)) / 4
	if body != "" && n == 0 {
		n = 1
	}
	return n
}

func (p *PgProvider) Ingest(ctx context.Context, rec Record) error {
	if Blocked(rec.Body) {
		return nil
	}
	conf := rec.Confidence
	if conf == 0 {
		conf = 1
	}
	emb, err := p.embed.Embed(ctx, rec.Body)
	if err != nil {
		return fmt.Errorf("embed: %w", err)
	}
	vec := pgvector.NewVector(emb)
	_, err = p.pool.Exec(ctx, `
INSERT INTO knowledge_records (workspace_id, vault, body, source, embedding, confidence, token_count)
VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		rec.WorkspaceID, rec.Vault, rec.Body, rec.Source, vec, conf, tokenCount(rec.Body))
	return err
}

func (p *PgProvider) Retrieve(ctx context.Context, q RetrieveQuery) ([]Snippet, error) {
	if os.Getenv("AEGIS_KNOWLEDGE_HYBRID") == "1" {
		if scored, err := p.HybridRetrieve(ctx, HybridQuery{RetrieveQuery: q, Rerank: DefaultRerankConfig()}); err == nil {
			out := make([]Snippet, len(scored))
			for i, s := range scored {
				out[i] = s.Snippet
			}
			return out, nil
		}
		// Fail-open to legacy vector-only query if migration 0076 is not yet applied (N3).
	}
	budget := q.BudgetTokens
	if budget <= 0 {
		budget = 1200
	}
	vaults := q.Vaults
	if vaults == nil {
		vaults = []string{}
	}
	emb, err := p.embed.Embed(ctx, q.Query)
	if err != nil {
		return nil, fmt.Errorf("embed: %w", err)
	}
	vec := pgvector.NewVector(emb)
	rows, err := p.pool.Query(ctx, `
SELECT body, vault, source, confidence, token_count
FROM knowledge_records
WHERE workspace_id = $1
  AND (cardinality($2::text[]) = 0 OR vault = ANY($2::text[]))
ORDER BY embedding <=> $3
LIMIT 20`, q.WorkspaceID, vaults, vec)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Snippet
	sum := 0
	for rows.Next() {
		var s Snippet
		if err := rows.Scan(&s.Text, &s.Vault, &s.Source, &s.Confidence, &s.Tokens); err != nil {
			return nil, err
		}
		if sum+s.Tokens > budget {
			break
		}
		sum += s.Tokens
		out = append(out, s)
	}
	return out, rows.Err()
}

func (p *PgProvider) Health(ctx context.Context) Health {
	if err := p.pool.Ping(ctx); err != nil {
		return Health{OK: false, LatencyP95Ms: 0}
	}
	return Health{OK: true, LatencyP95Ms: 0}
}

var _ Provider = (*PgProvider)(nil)
