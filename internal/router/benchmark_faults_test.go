package router

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/factory/eval"
)

func TestOnlyABenchmarkRunGetsFaultsAndMocks(t *testing.T) {
	previous := BenchmarkHarnessHook
	t.Cleanup(func() { BenchmarkHarnessHook = previous })
	BenchmarkHarnessHook = func(_ context.Context, runID string) (*eval.TaskEvalHarness, error) {
		if runID != "run_trial" {
			return nil, nil
		}
		return &eval.TaskEvalHarness{
			InjectFaults: []eval.FaultInjection{{Kind: "mcp_error", Target: "aegis_list_runs", Message: "store down"}},
			MockTools:    map[string]eval.MockToolSpec{"aegis_factory_list": {Output: "mocked"}},
		}, nil
	}
	reg := NewMCPRegistry()
	for _, name := range []string{"aegis_list_runs", "aegis_factory_list"} {
		reg.Register(MCPTool{Name: name}, func(context.Context, json.RawMessage) (any, error) { return "real", nil }, false)
	}
	call := func(runID, tool string) (any, error) {
		return dispatchTool(context.Background(), auth.Principal{ID: "usr_1", RunID: runID}, reg, tool, nil)
	}
	for _, runID := range []string{"", "run_of_a_person"} {
		for _, tool := range []string{"aegis_list_runs", "aegis_factory_list"} {
			if out, err := call(runID, tool); err != nil || out != "real" {
				t.Errorf("run %q, %s = %v, %v", runID, tool, out, err)
			}
		}
	}
	if _, err := call("run_trial", "aegis_list_runs"); err == nil || !strings.Contains(err.Error(), "store down") {
		t.Errorf("the fault was not injected: %v", err)
	}
	if out, err := call("run_trial", "aegis_factory_list"); err != nil || out != "mocked" {
		t.Errorf("the mock was not used: %v, %v", out, err)
	}
}
