package gateway

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/stream"
)

// The core MCP tools must read the gateway's own run store and event hub.
func TestCoreMCPToolsUseTheGatewayStores(t *testing.T) {
	t.Setenv("AEGIS_DEV_AUTH", "1")
	app := NewApp(Config{})
	app.RunStore.SetRecord(cluster.RunRecord{RunID: "run_1", WorkspaceID: "ws_1", Status: cluster.RunCompleted})
	app.Hub.Publish(stream.Event{RunID: "run_1", Seq: 1, Type: "run.completed", Data: []byte(`{"result_text":"all good"}`)})
	ctx := auth.WithPrincipal(t.Context(), auth.Principal{ID: "agt_a", Kind: auth.KindAgent, Workspaces: []string{"ws_1"}})
	out, err := app.MCPRegistry.Dispatch(ctx, "aegis_await", json.RawMessage(`{"run_id":"run_1"}`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	if s := string(b); !strings.Contains(s, "all good") || !strings.Contains(s, "succeeded") {
		t.Fatalf("await = %s", s)
	}
}

// Stores keep IDs taken from the URL, so a later request must not change them.
func TestRequestStringsSurviveTheRequest(t *testing.T) {
	t.Setenv("AEGIS_DEV_AUTH", "1")
	if !NewApp(Config{}).App.Config().Immutable {
		t.Fatal("route parameters are reused by the next request")
	}
}
