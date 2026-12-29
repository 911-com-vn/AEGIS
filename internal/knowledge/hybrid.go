package knowledge

import (
	"context"
	"fmt"
	"strings"

	"github.com/pgvector/pgvector-go"
)

// DF-06: Hybrid retrieval combining pgvector cosine similarity with PostgreSQL
// full-text search (tsvector / websearch_to_tsquery), weighted fusion, and
// optional fail-open cross-encoder reranking.

// HybridQuery extends RetrieveQuery with metadata filters and rerank tuning.
type HybridQuery struct {
	RetrieveQuery
	Filters  []MetadataCondition
	Catalog  map[string]MetadataFieldType
	Rerank   RerankConfig
	Reranker *HTTPReranker
}

// HybridRetrieve runs semantic + full-text queries on Postgres, fuses them
// with WeightedRerank, optionally applies HTTPReranker (fail-open per N3), and
// enforces the token budget.
func (p *PgProvider) HybridRetrieve(ctx context.Context, q HybridQuery) ([]ScoredSnippet, error) {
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

	extraArgs := []any{q.WorkspaceID, vaults, vec, q.Query}
	filterSQL := ""
	if len(q.Filters) > 0 && len(q.Catalog) > 0 {
		clause, fArgs, err := BuildMetadataSQL(q.Filters, q.Catalog, len(extraArgs)+1)
		if err != nil {
			return nil, err
		}
		if clause != "" {
			filterSQL = " AND " + clause
			extraArgs = append(extraArgs, fArgs...)
		}
	}

	sql := `
WITH sem AS (
    SELECT id, coalesce(doc_id, '') AS doc_id, body, vault, source, confidence, token_count,
           (1.0 - (embedding <=> $3)) AS vec_score,
           0.0::double precision AS kw_score
    FROM knowledge_records
    WHERE workspace_id = $1
      AND (cardinality($2::text[]) = 0 OR vault = ANY($2::text[]))` + filterSQL + `
    ORDER BY embedding <=> $3
    LIMIT 20
),
lex AS (
    SELECT id, coalesce(doc_id, '') AS doc_id, body, vault, source, confidence, token_count,
           0.0::double precision AS vec_score,
           ts_rank_cd(fts, websearch_to_tsquery('simple', $4)) AS kw_score
    FROM knowledge_records
    WHERE workspace_id = $1
      AND (cardinality($2::text[]) = 0 OR vault = ANY($2::text[]))` + filterSQL + `
      AND fts @@ websearch_to_tsquery('simple', $4)
    ORDER BY kw_score DESC
    LIMIT 20
)
SELECT doc_id, body, vault, coalesce(source, ''), confidence, token_count, vec_score, kw_score
FROM (SELECT * FROM sem UNION ALL SELECT * FROM lex) combined`

	rows, err := p.pool.Query(ctx, sql, extraArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var candidates []ScoredSnippet
	for rows.Next() {
		var s ScoredSnippet
		if err := rows.Scan(&s.DocID, &s.Text, &s.Vault, &s.Source, &s.Confidence, &s.Tokens, &s.VectorScore, &s.KeywordScore); err != nil {
			return nil, err
		}
		candidates = append(candidates, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	cfg := q.Rerank
	if cfg.TopN <= 0 {
		cfg.TopN = 20
	}
	ranked := WeightedRerank(candidates, cfg)
	if q.Reranker != nil && strings.TrimSpace(q.Reranker.Endpoint) != "" && len(ranked) > 1 {
		if reranked, err := q.Reranker.Rerank(ctx, q.Query, ranked, cfg.TopN); err == nil && len(reranked) > 0 {
			ranked = reranked
		}
		// Fail-open to weighted hybrid results on reranker failure (N3).
	}

	out := make([]ScoredSnippet, 0, len(ranked))
	sum := 0
	for _, s := range ranked {
		if sum+s.Tokens > budget {
			break
		}
		sum += s.Tokens
		out = append(out, s)
	}
	return out, nil
}
