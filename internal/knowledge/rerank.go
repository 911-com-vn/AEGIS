package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/decision"
	"github.com/aegis/aegis/internal/redact"
)

// DF-06: Weighted hybrid reranking (vector + keyword/FTS) and optional
// cross-encoder HTTP reranker that fails open to weighted scoring (N3).

// ScoredSnippet carries retrieval scores for hybrid fusion and reranking.
type ScoredSnippet struct {
	Snippet
	DocID        string
	VectorScore  float64
	KeywordScore float64
	Score        float64
}

// SnippetReranker is satisfied by both HTTPReranker and Decision2Reranker.
type SnippetReranker interface {
	Rerank(ctx context.Context, query string, docs []ScoredSnippet, topN int) ([]ScoredSnippet, error)
}

// RerankConfig controls weighted fusion, threshold filtering, and top-N cut.
type RerankConfig struct {
	VectorWeight   float64
	KeywordWeight  float64
	ScoreThreshold float64
	TopN           int
}

// DefaultRerankConfig favors semantic similarity while preserving exact-term recall.
func DefaultRerankConfig() RerankConfig {
	return RerankConfig{VectorWeight: 0.7, KeywordWeight: 0.3}
}

// WeightedRerank deduplicates by (vault, doc_id|source|text), normalizes keyword
// scores to [0,1], computes weighted fusion score, filters by ScoreThreshold,
// and returns at most TopN items sorted descending by Score.
func WeightedRerank(items []ScoredSnippet, cfg RerankConfig) []ScoredSnippet {
	vw := cfg.VectorWeight
	kw := cfg.KeywordWeight
	if vw == 0 && kw == 0 {
		vw, kw = 0.7, 0.3
	}
	seen := map[string]int{}
	unique := make([]ScoredSnippet, 0, len(items))
	maxKW := 0.0
	for _, it := range items {
		key := it.Vault + "\x00" + it.DocID
		if it.DocID == "" {
			key = it.Vault + "\x00" + it.Source + "\x00" + it.Text
		}
		if idx, ok := seen[key]; ok {
			if it.VectorScore > unique[idx].VectorScore {
				unique[idx].VectorScore = it.VectorScore
			}
			if it.KeywordScore > unique[idx].KeywordScore {
				unique[idx].KeywordScore = it.KeywordScore
			}
			if unique[idx].KeywordScore > maxKW {
				maxKW = unique[idx].KeywordScore
			}
			continue
		}
		if it.KeywordScore > maxKW {
			maxKW = it.KeywordScore
		}
		seen[key] = len(unique)
		unique = append(unique, it)
	}
	out := make([]ScoredSnippet, 0, len(unique))
	for _, it := range unique {
		normKW := 0.0
		if maxKW > 0 {
			normKW = it.KeywordScore / maxKW
		}
		vec := clamp01(it.VectorScore)
		score := vw*vec + kw*normKW
		if cfg.ScoreThreshold > 0 && score < cfg.ScoreThreshold {
			continue
		}
		it.Score = score
		out = append(out, it)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Confidence > out[j].Confidence
	})
	if cfg.TopN > 0 && len(out) > cfg.TopN {
		out = out[:cfg.TopN]
	}
	return out
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// HTTPReranker calls an optional external cross-encoder rerank endpoint
// (AEGIS_RERANK_URL). On any error or timeout callers fall back to WeightedRerank.
type HTTPReranker struct {
	Endpoint string
	APIKey   string
	Model    string
	Client   *http.Client
}

func NewHTTPReranker(endpoint, apiKey, model string) *HTTPReranker {
	return &HTTPReranker{
		Endpoint: strings.TrimSpace(endpoint),
		APIKey:   strings.TrimSpace(apiKey),
		Model:    strings.TrimSpace(model),
		Client: &http.Client{
			Timeout:   2 * time.Second,
			Transport: redact.SafeTransport(nil),
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (r *HTTPReranker) Rerank(ctx context.Context, query string, docs []ScoredSnippet, topN int) ([]ScoredSnippet, error) {
	if r == nil || r.Endpoint == "" || len(docs) == 0 {
		return docs, nil
	}
	texts := make([]string, len(docs))
	for i, d := range docs {
		texts[i] = d.Text
	}
	payload, err := json.Marshal(map[string]any{
		"model":     r.Model,
		"query":     query,
		"documents": texts,
		"top_n":     topN,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(redact.WithSensitiveHTTPLog(ctx), http.MethodPost, r.Endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, redact.SanitizeHTTPError(redact.WithSensitiveHTTPLog(ctx), err)
	}
	req.Header.Set("Content-Type", "application/json")
	if r.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+r.APIKey)
	}
	client := r.Client
	if client == nil {
		client = &http.Client{
			Timeout:   2 * time.Second,
			Transport: redact.SafeTransport(nil),
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	resp, err := redact.DoSensitiveHTTP(client, req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("reranker HTTP %d", resp.StatusCode)
	}
	raw, err := redact.ReadBounded(resp.Body, 1<<20)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Results []struct {
			Index          int     `json:"index"`
			RelevanceScore float64 `json:"relevance_score"`
		} `json:"results"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	out := make([]ScoredSnippet, 0, len(parsed.Results))
	for _, res := range parsed.Results {
		if res.Index < 0 || res.Index >= len(docs) {
			continue
		}
		item := docs[res.Index]
		item.Score = res.RelevanceScore
		out = append(out, item)
	}
	if len(out) == 0 {
		return docs, nil
	}
	if topN > 0 && len(out) > topN {
		out = out[:topN]
	}
	return out, nil
}

// Decision2Reranker uses Google Gemini Decision 2 (~170ms, zero output tokens)
// to semantically rerank hybrid-retrieved snippets without an external rerank
// microservice. Falls back cleanly to the input weighted order when disabled,
// sovereign, or unavailable.
type Decision2Reranker struct {
	Client         *decision.Client
	Sovereign      bool
	DecisionWeight float64 // default 0.60 (blended with 0.40 hybrid score)
}

func (r *Decision2Reranker) Rerank(ctx context.Context, query string, docs []ScoredSnippet, topN int) ([]ScoredSnippet, error) {
	if r == nil || r.Client == nil || !r.Client.Enabled() || r.Sovereign || len(docs) == 0 {
		if topN > 0 && len(docs) > topN {
			return docs[:topN], nil
		}
		return docs, nil
	}
	dw := r.DecisionWeight
	if dw <= 0 || dw > 1 {
		dw = 0.60
	}
	cands := make([]decision.RerankCandidate, len(docs))
	for i, d := range docs {
		cands[i] = decision.RerankCandidate{
			ID:     fmt.Sprintf("%d", i),
			Source: d.Source,
			Text:   d.Text,
		}
	}
	scores, ok := r.Client.RerankSnippets(ctx, r.Sovereign, query, cands)
	if !ok {
		if topN > 0 && len(docs) > topN {
			return docs[:topN], nil
		}
		return docs, nil
	}
	byIdx := make(map[string]float64, len(scores))
	for _, s := range scores {
		byIdx[s.ID] = s.Score
	}
	out := make([]ScoredSnippet, len(docs))
	for i, d := range docs {
		if ds, found := byIdx[fmt.Sprintf("%d", i)]; found {
			d.Score = dw*ds + (1.0-dw)*clamp01(d.Score)
		}
		out[i] = d
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Confidence > out[j].Confidence
	})
	if topN > 0 && len(out) > topN {
		out = out[:topN]
	}
	return out, nil
}
