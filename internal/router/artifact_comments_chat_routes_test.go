package router

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
)

func TestArtifactComments_PassageAndPromptInjection(t *testing.T) {
	store := NewCommentsAndChatStore()
	c1 := store.AddComment(ArtifactComment{
		WorkspaceID: "ws_a", ArtifactID: "art_1", WorkItemID: "wi_1",
		AnchorQuote: "delete all rows", Body: "Use soft delete instead", AuthorID: "usr_alice", AuthorKind: "human",
	})
	c2 := store.AddComment(ArtifactComment{
		WorkspaceID: "ws_a", ArtifactID: "art_1", WorkItemID: "wi_1",
		AnchorQuote: "retry 3 times", Body: "Looks good", AuthorID: "usr_alice", AuthorKind: "human",
	})
	store.SetCommentResolved("art_1", c2.ID, true, "usr_alice")

	promptBlock := FormatUnresolvedAnnotationsPrompt(store.ListArtifactComments("art_1"))
	if !strings.Contains(promptBlock, "Use soft delete instead") || strings.Contains(promptBlock, "Looks good") {
		t.Fatalf("expected only unresolved comment in prompt block, got:\n%s", promptBlock)
	}
	if c1.ID == "" {
		t.Fatalf("expected generated comment id")
	}
}

func TestAgentChat_StandingThreadAndWorkItemHandoff(t *testing.T) {
	idp := auth.NewMockProvider([]byte("chat-handoff-test-secret-32bytes"), "iss", "aud")
	app := fiber.New()
	store := NewCommentsAndChatStore()
	var capturedTranscript string
	RegisterArtifactCommentsAndChatRoutes(
		NewAPIGroup(app, idp, audit.NoopLedger{}),
		store,
		func(_ context.Context, _ AgentChatThread, transcript string, _ auth.Principal) (string, error) {
			capturedTranscript = transcript
			return "wi_handed_off_1", nil
		},
		audit.NoopLedger{},
	)

	tok, _ := idp.Issue(auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}})
	do := func(method, path string, body any) (int, map[string]any) {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Authorization", "Bearer "+tok)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test: %v", err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	code, created := do(http.MethodPost, "/api/v1/factories/fac_1/chats", map[string]any{
		"workspace_id": "ws_a", "title": "Plan billing refactor", "worker_name": "foreman",
	})
	if code != http.StatusCreated {
		t.Fatalf("expected 201 create thread, got %d", code)
	}
	threadID := created["thread"].(map[string]any)["id"].(string)

	code, _ = do(http.MethodPost, "/api/v1/chats/"+threadID+"/messages", map[string]any{
		"body": "Keep migrations up-only and add unit tests.",
	})
	if code != http.StatusCreated {
		t.Fatalf("expected 201 append message, got %d", code)
	}

	code, handoffRes := do(http.MethodPost, "/api/v1/chats/"+threadID+"/handoff", nil)
	if code != http.StatusCreated || handoffRes["work_item_id"] != "wi_handed_off_1" {
		t.Fatalf("expected 201 handoff with wi_handed_off_1, got %d %+v", code, handoffRes)
	}
	if !strings.Contains(capturedTranscript, "Keep migrations up-only") {
		t.Fatalf("expected transcript passed to handoff creator, got %q", capturedTranscript)
	}
}

func TestAgentChat_ResponderSyncAndAsyncPending(t *testing.T) {
	idp := auth.NewMockProvider([]byte("chat-resp-test-secret-32-bytes!!"), "iss", "aud")
	app := fiber.New()
	store := NewCommentsAndChatStore()
	RegisterArtifactCommentsAndChatRoutesFull(
		NewAPIGroup(app, idp, audit.NoopLedger{}),
		store,
		nil,
		func(_ context.Context, _ AgentChatThread, _ []AgentChatMessage, latest AgentChatMessage, _ auth.Principal) (string, string, error) {
			if strings.Contains(latest.Body, "async") {
				return "run_chat_async1", "", nil
			}
			return "run_chat_sync1", "Hello from @foreman!", nil
		},
		nil,
		nil,
		audit.NoopLedger{},
	)

	tok, _ := idp.Issue(auth.Principal{ID: "usr_bob", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}})
	do := func(method, path string, body any) (int, map[string]any) {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Authorization", "Bearer "+tok)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test: %v", err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	_, created := do(http.MethodPost, "/api/v1/factories/fac_1/chats", map[string]any{
		"workspace_id": "ws_a", "title": "Responder check", "worker_name": "foreman",
	})
	threadID := created["thread"].(map[string]any)["id"].(string)

	code, syncRes := do(http.MethodPost, "/api/v1/chats/"+threadID+"/messages", map[string]any{"body": "hi"})
	if code != http.StatusCreated {
		t.Fatalf("sync msg status=%d", code)
	}
	replyMsg, ok := syncRes["reply_message"].(map[string]any)
	if !ok || replyMsg["author_kind"] != "agent" || replyMsg["body"] != "Hello from @foreman!" {
		t.Fatalf("expected immediate agent reply, got %+v", syncRes)
	}

	code, asyncRes := do(http.MethodPost, "/api/v1/chats/"+threadID+"/messages", map[string]any{"body": "please run async"})
	if code != http.StatusCreated || asyncRes["reply_pending"] != true || asyncRes["reply_run_id"] != "run_chat_async1" {
		t.Fatalf("expected async reply_pending=true, got %d %+v", code, asyncRes)
	}
}
