package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/decision"
	"github.com/aegis/aegis/internal/knowledge"
	"github.com/aegis/aegis/internal/router"
	"github.com/jackc/pgx/v5/pgxpool"
)

// registerKnowledgeMCP mounts the 11 read-only DF-10 Knowledge MCP tools onto
// the existing app.MCPRegistry without modifying RegisterMCPRoutes.
func registerKnowledgeMCP(reg *router.MCPRegistry, pool *pgxpool.Pool, prov knowledge.Provider, decisionCli *decision.Client) {
	if reg == nil || pool == nil {
		return
	}
	store := &pgKnowledgeMCPStore{pool: pool, prov: prov}
	if ep := os.Getenv("AEGIS_RERANK_URL"); ep != "" {
		store.reranker = knowledge.NewHTTPReranker(ep, os.Getenv("AEGIS_RERANK_API_KEY"), os.Getenv("AEGIS_RERANK_MODEL"))
	} else if decisionCli != nil && decisionCli.Enabled() {
		sov := strings.EqualFold(strings.TrimSpace(os.Getenv("AEGIS_WORKSPACE_MODE")), "sovereign")
		store.reranker = &knowledge.Decision2Reranker{Client: decisionCli, Sovereign: sov}
	}
	router.RegisterKnowledgeMCPTools(reg, store)
}

type pgKnowledgeMCPStore struct {
	pool     *pgxpool.Pool
	prov     knowledge.Provider
	reranker knowledge.SnippetReranker
}

func (s *pgKnowledgeMCPStore) ListVaults(ctx context.Context, workspaceID string) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
SELECT DISTINCT vault FROM knowledge_records WHERE workspace_id = $1
UNION
SELECT DISTINCT vault FROM knowledge_documents WHERE workspace_id = $1
ORDER BY 1`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *pgKnowledgeMCPStore) Search(ctx context.Context, workspaceID, query, mode string, vaults []string, limit int) ([]knowledge.Snippet, error) {
	budget := 1200
	switch mode {
	case "deep":
		budget = 2400
	case "research":
		budget = 4800
	}
	if vaults == nil {
		vaults = []string{}
	}
	// DF-08: extract structured metadata filters (e.g. repo:aegis tier:p1).
	cleanQuery, filters := knowledge.ExtractQueryFilters(query, knowledge.DefaultMetadataCatalog)
	if s.prov != nil {
		if pg, ok := s.prov.(*knowledge.PgProvider); ok {
			scored, err := pg.HybridRetrieve(ctx, knowledge.HybridQuery{
				RetrieveQuery: knowledge.RetrieveQuery{
					WorkspaceID:  workspaceID,
					Query:        cleanQuery,
					Vaults:       vaults,
					BudgetTokens: budget,
				},
				Filters:  filters,
				Catalog:  knowledge.DefaultMetadataCatalog,
				Rerank:   knowledge.RerankConfig{VectorWeight: 0.7, KeywordWeight: 0.3, TopN: limit},
				Reranker: s.reranker,
			})
			if err == nil {
				out := make([]knowledge.Snippet, len(scored))
				for i, sn := range scored {
					out[i] = sn.Snippet
				}
				return out, nil
			}
			// Fail-open to FTS fallback if embedding/vector query fails (N3).
		} else {
			return s.prov.Retrieve(ctx, knowledge.RetrieveQuery{
				WorkspaceID:  workspaceID,
				Query:        cleanQuery,
				Vaults:       vaults,
				BudgetTokens: budget,
			})
		}
	}
	// Fallback to Postgres FTS (with optional DF-08 metadata filters) when no embedder is configured.
	// Normalize nil/empty vaults via coalesce(cardinality(...), 0) = 0 (fixes DF-10).
	args := []any{workspaceID, vaults, cleanQuery}
	filterClause := ""
	if len(filters) > 0 {
		if clause, fArgs, err := knowledge.BuildMetadataSQL(filters, knowledge.DefaultMetadataCatalog, 4); err == nil && clause != "" {
			filterClause = " AND " + clause
			args = append(args, fArgs...)
		}
	}
	limitPH := "$" + strconv.Itoa(len(args)+1)
	args = append(args, limit)
	sqlQuery := `
SELECT body, vault, coalesce(source, ''), confidence, token_count,
       ts_rank_cd(fts, websearch_to_tsquery('simple', $3)) AS kw_score
FROM knowledge_records
WHERE workspace_id = $1
  AND (coalesce(cardinality($2::text[]), 0) = 0 OR vault = ANY($2::text[]))
  AND fts @@ websearch_to_tsquery('simple', $3)` + filterClause + `
ORDER BY kw_score DESC
LIMIT ` + limitPH
	rows, err := s.pool.Query(ctx, sqlQuery, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var scored []knowledge.ScoredSnippet
	for rows.Next() {
		var sn knowledge.ScoredSnippet
		if err := rows.Scan(&sn.Text, &sn.Vault, &sn.Source, &sn.Confidence, &sn.Tokens, &sn.KeywordScore); err != nil {
			return nil, err
		}
		scored = append(scored, sn)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if s.reranker != nil && len(scored) > 1 {
		if reranked, err := s.reranker.Rerank(ctx, query, scored, limit); err == nil && len(reranked) > 0 {
			scored = reranked
		}
		// Fail-open to FTS rank on reranker error (N3).
	}
	var out []knowledge.Snippet
	sum := 0
	for _, sn := range scored {
		toks := sn.Tokens
		if toks <= 0 && sn.Text != "" {
			toks = (len([]rune(sn.Text)) + 3) / 4
		}
		if sum+toks > budget && len(out) > 0 {
			break
		}
		sum += toks
		out = append(out, sn.Snippet)
	}
	return out, nil
}

func escapeLikePattern(p string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(p)
}

func (s *pgKnowledgeMCPStore) Grep(ctx context.Context, workspaceID, pattern, cursor string, deadline time.Duration) ([]knowledge.Snippet, string, error) {
	scanCtx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	afterID := int64(0)
	if cursor != "" {
		afterID, _ = strconv.ParseInt(cursor, 10, 64)
	}
	rows, err := s.pool.Query(scanCtx, `
SELECT id, body, vault, coalesce(source, ''), confidence, token_count
FROM knowledge_records
WHERE workspace_id = $1
  AND id > $2
  AND body ILIKE '%' || $3 || '%' ESCAPE '\'
ORDER BY id ASC
LIMIT 21`, workspaceID, afterID, escapeLikePattern(pattern))
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var out []knowledge.Snippet
	var lastID int64
	hasMore := false
	for rows.Next() {
		var id int64
		var sn knowledge.Snippet
		if err := rows.Scan(&id, &sn.Text, &sn.Vault, &sn.Source, &sn.Confidence, &sn.Tokens); err != nil {
			return nil, "", err
		}
		if len(out) == 20 {
			hasMore = true
			break
		}
		lastID = id
		out = append(out, sn)
	}
	next := ""
	if hasMore {
		next = strconv.FormatInt(lastID, 10)
	}
	return out, next, rows.Err()
}

func (s *pgKnowledgeMCPStore) ReadDocument(ctx context.Context, workspaceID, docID string, offset, limit int) (string, string, error) {
	var title, content string
	err := s.pool.QueryRow(ctx, `
SELECT title, content FROM knowledge_documents WHERE workspace_id = $1 AND id = $2`,
		workspaceID, docID).Scan(&title, &content)
	if err != nil {
		return "", "", err
	}
	if offset < 0 {
		offset = 0
	}
	if offset >= len(content) {
		return title, "", nil
	}
	end := offset + limit
	if end > len(content) {
		end = len(content)
	}
	return title, content[offset:end], nil
}

func (s *pgKnowledgeMCPStore) ReadChunk(ctx context.Context, workspaceID, chunkID string) (string, string, error) {
	var docID, body string
	err := s.pool.QueryRow(ctx, `
SELECT document_id, body FROM knowledge_chunks WHERE workspace_id = $1 AND id = $2`,
		workspaceID, chunkID).Scan(&docID, &body)
	return docID, body, err
}

func (s *pgKnowledgeMCPStore) GetOutline(ctx context.Context, workspaceID, docID string) ([]knowledge.OutlineNode, error) {
	var content string
	if err := s.pool.QueryRow(ctx, `
SELECT content FROM knowledge_documents WHERE workspace_id = $1 AND id = $2`,
		workspaceID, docID).Scan(&content); err != nil {
		return nil, err
	}
	return knowledge.ExtractOutline(content), nil
}

func (s *pgKnowledgeMCPStore) ListFiles(ctx context.Context, workspaceID, vault, cursor string, limit int) ([]map[string]any, string, error) {
	var b strings.Builder
	b.Grow(160)
	b.WriteString(`SELECT id, vault, title, source, updated_at FROM knowledge_documents WHERE workspace_id = $1`)
	args := make([]any, 0, 4)
	args = append(args, workspaceID)
	if vault != "" {
		args = append(args, vault)
		fmt.Fprintf(&b, ` AND vault = $%d`, len(args))
	}
	if cursor != "" {
		args = append(args, cursor)
		fmt.Fprintf(&b, ` AND id < $%d`, len(args))
	}
	args = append(args, limit+1)
	fmt.Fprintf(&b, ` ORDER BY id DESC LIMIT $%d`, len(args))
	rows, err := s.pool.Query(ctx, b.String(), args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var out []map[string]any
	hasMore := false
	lastID := ""
	for rows.Next() {
		var id, v, title, src string
		var upd time.Time
		if err := rows.Scan(&id, &v, &title, &src, &upd); err != nil {
			return nil, "", err
		}
		if len(out) == limit {
			hasMore = true
			break
		}
		lastID = id
		out = append(out, map[string]any{"id": id, "vault": v, "title": title, "source": src, "updated_at": upd})
	}
	next := ""
	if hasMore {
		next = lastID
	}
	return out, next, rows.Err()
}

func (s *pgKnowledgeMCPStore) GetMetadata(ctx context.Context, workspaceID, docID string) (map[string]any, error) {
	var raw []byte
	if err := s.pool.QueryRow(ctx, `
SELECT metadata FROM knowledge_documents WHERE workspace_id = $1 AND id = $2`,
		workspaceID, docID).Scan(&raw); err != nil {
		return nil, err
	}
	out := map[string]any{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return out, nil
}

func (s *pgKnowledgeMCPStore) Recent(ctx context.Context, workspaceID string, limit int) ([]map[string]any, error) {
	rows, err := s.pool.Query(ctx, `
SELECT id, vault, title, updated_at
FROM knowledge_documents
WHERE workspace_id = $1
ORDER BY updated_at DESC, id DESC
LIMIT $2`, workspaceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var id, v, title string
		var upd time.Time
		if err := rows.Scan(&id, &v, &title, &upd); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"id": id, "vault": v, "title": title, "updated_at": upd})
	}
	return out, rows.Err()
}

func (s *pgKnowledgeMCPStore) TidyFindings(ctx context.Context, workspaceID string, limit int) ([]map[string]any, error) {
	rows, err := s.pool.Query(ctx, `
SELECT id, vault, title, 'stale' AS kind
FROM knowledge_documents
WHERE workspace_id = $1 AND updated_at < NOW() - INTERVAL '90 days'
ORDER BY updated_at ASC, id ASC
LIMIT $2`, workspaceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var id, v, title, kind string
		if err := rows.Scan(&id, &v, &title, &kind); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"doc_id": id, "vault": v, "title": title, "kind": kind})
	}
	return out, rows.Err()
}

func (s *pgKnowledgeMCPStore) Health(ctx context.Context) knowledge.Health {
	if s.prov != nil {
		return s.prov.Health(ctx)
	}
	if err := s.pool.Ping(ctx); err != nil {
		return knowledge.Health{OK: false}
	}
	return knowledge.Health{OK: true}
}

var _ router.KnowledgeMCPStore = (*pgKnowledgeMCPStore)(nil)
