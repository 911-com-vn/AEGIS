package router

import (
	"context"
	"encoding/json"
	"testing"
)

func TestSearchAndDescribeMCPToolsRespectsS11AndCaps(t *testing.T) {
	reg := NewMCPRegistry()
	reg.Register(MCPTool{
		Name:        "aegis_dispatch",
		Description: "Dispatch a new coding run",
		InputSchema: json.RawMessage(`{"type":"object"}`),
	}, func(context.Context, json.RawMessage) (any, error) { return nil, nil }, false)
	reg.Register(MCPTool{
		Name:        "aegis_list_runs",
		Description: "List runs in workspace",
		InputSchema: json.RawMessage(`{"type":"object"}`),
	}, func(context.Context, json.RawMessage) (any, error) { return nil, nil }, false)
	// Hidden S11 tool MUST never surface in discovery.
	reg.Register(MCPTool{
		Name:        "aegis_approve",
		Description: "Approve dangerous action",
		InputSchema: json.RawMessage(`{"type":"object"}`),
	}, func(context.Context, json.RawMessage) (any, error) { return nil, nil }, true)

	visible := reg.ToolsList()
	res := SearchMCPTools(visible, []string{"aegis_dispatch"}, 5)
	if len(res) == 0 || res[0].Name != "aegis_dispatch" || !res[0].Strong || len(res[0].InputSchema) == 0 {
		t.Fatalf("expected strong match with schema for aegis_dispatch, got %+v", res)
	}
	for _, r := range res {
		if r.Name == "aegis_approve" {
			t.Fatal("S11 hidden tool leaked into SearchMCPTools")
		}
	}

	desc := DescribeMCPTools(visible, []string{"aegis_list_runs", "aegis_approve"}, 10)
	if len(desc) != 1 || desc[0].Name != "aegis_list_runs" {
		t.Fatalf("expected only visible tool aegis_list_runs, got %+v", desc)
	}
}
