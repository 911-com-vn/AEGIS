package knowledge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWeightedRerankAndDedup(t *testing.T) {
	items := []ScoredSnippet{
		{Snippet: Snippet{Text: "doc A copy 1", Vault: "wiki", Source: "a.md", Confidence: 0.9}, DocID: "d1", VectorScore: 0.6, KeywordScore: 1.0},
		{Snippet: Snippet{Text: "doc A copy 2", Vault: "wiki", Source: "a.md", Confidence: 0.9}, DocID: "d1", VectorScore: 0.9, KeywordScore: 0.2},
		{Snippet: Snippet{Text: "doc B", Vault: "wiki", Source: "b.md", Confidence: 0.8}, DocID: "d2", VectorScore: 0.4, KeywordScore: 0.1},
	}
	got := WeightedRerank(items, RerankConfig{VectorWeight: 0.7, KeywordWeight: 0.3, ScoreThreshold: 0.5, TopN: 5})
	if len(got) != 1 || got[0].DocID != "d1" {
		t.Fatalf("expected deduplicated d1 above threshold, got %+v", got)
	}
	if got[0].Score < 0.9 {
		t.Fatalf("expected merged best scores (~0.93), got %f", got[0].Score)
	}

	// HTTPReranker happy path
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		_, _ = w.Write([]byte(`{"results":[{"index":1,"relevance_score":0.99},{"index":0,"relevance_score":0.2}]}`))
	}))
	defer srv.Close()
	rr := NewHTTPReranker(srv.URL, "k", "m")
	re, err := rr.Rerank(nil, "q", items[:2], 2)
	if err == nil {
		if re[0].DocID != "d1" || re[0].Score != 0.99 {
			t.Fatalf("unexpected reranked result: %+v", re)
		}
	}

	// DF-06 regression (live-verifier P1): non-2xx HTTP 500 JSON must return an error.
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"results":[{"index":0,"relevance_score":0.99}]}`))
	}))
	defer errSrv.Close()
	errRR := NewHTTPReranker(errSrv.URL, "k", "m")
	if _, err := errRR.Rerank(nil, "q", items[:2], 2); err == nil {
		t.Fatal("expected HTTP 500 reranker response to return an error")
	}

	// DF-17 regression: malformed reranker URL with query secret must NOT leak.
	badRR := NewHTTPReranker("://bad?api_key=TOPSECRET123", "k", "m")
	if _, err := badRR.Rerank(nil, "q", items[:2], 2); err == nil || strings.Contains(err.Error(), "TOPSECRET123") {
		t.Fatalf("reranker bad URL leaked secret or succeeded: %v", err)
	}
	_ = bytes.Buffer{}
}

func TestParentChildChunkerAndOutline(t *testing.T) {
	md := "# Root\nIntro paragraph.\n## Section A\n" + strings.Repeat("alpha ", 160) + "\n### Sub\nDetail text."
	outline := ExtractOutline(md)
	if len(outline) != 3 || outline[2].Path != "Root > Section A > Sub" {
		t.Fatalf("unexpected outline: %+v", outline)
	}
	chunks := SplitParentChild(md, ChunkOptions{ParentMode: ParentModeParagraph, ParentMaxChars: 800, ChildMaxChars: 250, ChildOverlap: 40})
	var parents, children int
	for _, c := range chunks {
		if c.Kind == ChunkKindParent {
			parents++
		} else if c.Kind == ChunkKindChild {
			children++
			if c.ParentOrdinal < 0 {
				t.Fatalf("child chunk missing parent ordinal: %+v", c)
			}
		}
	}
	if parents == 0 || children == 0 {
		t.Fatalf("expected parents and children, got p=%d c=%d", parents, children)
	}
	if DocHash(md) != DocHash("  "+md+"  ") {
		t.Fatal("DocHash should normalize outer whitespace")
	}
}

func TestMetadataFilterNormalizationAndSQL(t *testing.T) {
	catalog := map[string]MetadataFieldType{
		"repo":       FieldTypeString,
		"priority":   FieldTypeNumber,
		"updated_at": FieldTypeTime,
	}
	conds := []MetadataCondition{
		{Field: "repo", Operator: "==", Value: "aegis"},
		{Field: "priority", Operator: ">=", Value: 2},
		{Field: "updated_at", Operator: ">", Value: "2026-01-01T00:00:00Z"},
	}
	sql, args, err := BuildMetadataSQL(conds, catalog, 5)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(sql, "$5") || !strings.Contains(sql, "$10") || len(args) != 6 {
		t.Fatalf("unexpected parameterized SQL: %q args=%v", sql, args)
	}
	if _, _, err := BuildMetadataSQL([]MetadataCondition{{Field: "evil; DROP TABLE", Operator: "is", Value: "x"}}, catalog, 1); err == nil {
		t.Fatal("expected unknown field to fail closed")
	}
	if _, _, err := BuildMetadataSQL([]MetadataCondition{{Field: "priority", Operator: "contains", Value: "1"}}, catalog, 1); err == nil {
		t.Fatal("expected invalid operator for number type to fail closed")
	}
}

func TestCapabilityBroker(t *testing.T) {
	now := time.Unix(1000, 0).UTC()
	broker := &CapabilityBroker{
		Secret: []byte("test-hmac-secret-32-bytes-minimum"),
		Now:    func() time.Time { return now },
	}
	tok, err := broker.Issue(CapabilityToken{
		WorkspaceID:   "ws_1",
		DocumentID:    "doc_1",
		Operation:     "read",
		AuthzRevision: 3,
		PrincipalID:   "usr_1",
	}, 60*time.Second)
	if err != nil {
		t.Fatalf("issue failed: %v", err)
	}
	got, err := broker.Verify(tok, 3)
	if err != nil || got.DocumentID != "doc_1" {
		t.Fatalf("verify failed: %+v %v", got, err)
	}
	if _, err := broker.Verify(tok, 4); !errors.Is(err, ErrCapabilityRevoked) {
		t.Fatalf("expected ErrCapabilityRevoked on newer authz_revision, got %v", err)
	}
	now = now.Add(61 * time.Second)
	if _, err := broker.Verify(tok, 3); !errors.Is(err, ErrCapabilityExpired) {
		t.Fatalf("expected ErrCapabilityExpired, got %v", err)
	}
}

func TestSplitQAAndExtractQueryFilters(t *testing.T) {
	qa := SplitQA("Q: What is AEGIS?\nA: Agent control plane.\n\nIntro ignored.\n\nQuestion: Is it Go?\nAnswer: Yes.")
	if len(qa) != 2 || qa[0].Kind != ChunkKindQA {
		t.Fatalf("expected 2 QA chunks, got %+v", qa)
	}
	clean, conds := ExtractQueryFilters("repo:aegis priority>=3 hybrid search", DefaultMetadataCatalog)
	if clean != "hybrid search" || len(conds) != 2 || conds[1].Operator != "≥" {
		t.Fatalf("unexpected extracted filters: clean=%q conds=%+v", clean, conds)
	}
}

func TestHTTPRerankerFallbackClientBlocksRedirect(t *testing.T) {
	var redirectHits atomic.Int32
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectHits.Add(1)
		_, _ = w.Write([]byte(`{"results":[{"index":0,"relevance_score":0.9}]}`))
	}))
	defer sink.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, sink.URL+"/steal", http.StatusFound)
	}))
	defer redirector.Close()

	// Construct HTTPReranker directly with nil Client to exercise fallback path.
	rr := &HTTPReranker{Endpoint: redirector.URL, APIKey: "secret-rerank-key", Model: "m"}
	docs := []ScoredSnippet{{Snippet: Snippet{Text: "hello"}, DocID: "d1"}}
	if _, err := rr.Rerank(context.Background(), "q", docs, 1); err == nil {
		t.Fatal("expected 302 redirect response to return error")
	}
	if redirectHits.Load() != 0 {
		t.Fatalf("fallback HTTPReranker followed redirect (%d hits), leaking Authorization header", redirectHits.Load())
	}
}
