package memory

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/decision"
)

func TestFindSemanticDuplicates_SkipsLockedAndDetectsParaphrase(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(decision.CreateDecisionResponse{
			Answers: map[string]decision.Answer{
				"dup_0": {Type: decision.QuestionTypeNoul, Noul: 0.96, Confidence: 0.95},
				"con_0": {Type: decision.QuestionTypeNoul, Noul: 0.01, Confidence: 0.98},
			},
		})
	}))
	defer srv.Close()

	cli := decision.NewClient(decision.Config{
		Enabled: true, Provider: "gemini", APIKey: "k", Model: decision.DefaultModel,
		Endpoint: srv.URL, Timeout: 2 * time.Second, AllowLoopback: true, HTTPClient: srv.Client(),
	})

	entries := []MemoryEntry{
		{ID: "e1", WorkspaceID: "ws_1", ScopeKind: ScopeFactory, ScopeID: "fac_1", Kind: KindRule, Title: "Go path", Content: "Use c:\\go\\bin\\go.exe on Windows"},
		{ID: "e2", WorkspaceID: "ws_1", ScopeKind: ScopeFactory, ScopeID: "fac_1", Kind: KindRule, Title: "Windows Go", Content: "Run Go commands with full path c:\\go\\bin\\go.exe"},
		{ID: "e3", WorkspaceID: "ws_1", ScopeKind: ScopeFactory, ScopeID: "fac_1", Kind: KindRule, Title: "Pinned", Content: "Locked admin rule", Locked: true},
	}

	res := FindSemanticDuplicates(context.Background(), cli, false, entries)
	if len(res.MergePairs) != 1 || res.MergePairs[0] != [2]string{"e1", "e2"} {
		t.Fatalf("expected merge pair [e1 e2], got %+v", res)
	}
}
