package main

import (
	"context"
	"errors"
	"testing"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/router"
	"github.com/hibiken/asynq"
)

type lastTask struct{ sent []queue.DispatchTask }

func (l *lastTask) PublishDispatch(_ context.Context, _ string, t queue.DispatchTask) error {
	l.sent = append(l.sent, t)
	return nil
}

func TestRunTokenIsAddedOnTheWayToTheNode(t *testing.T) {
	runs := cluster.NewRunStateStore()
	runs.SetRecord(cluster.RunRecord{RunID: "run_1", WorkspaceID: "ws_1", Status: cluster.RunQueued, StartedBy: "usr_token_h"})
	runs.SetRecord(cluster.RunRecord{RunID: "run_2", WorkspaceID: "ws_1", Status: cluster.RunQueued, StartedBy: "agt_run_1", ParentRunID: "run_1"})
	out := &lastTask{}
	send := func(url string, task queue.DispatchTask) (queue.DispatchTask, error) {
		out.sent = nil
		err := withRunTokens(out, router.NewRunTokens([]byte("k"), runs), runs, url).PublishDispatch(t.Context(), "node", task)
		if len(out.sent) == 0 {
			return queue.DispatchTask{}, err
		}
		return out.sent[0], err
	}
	const url = "https://gw/mcp"
	if got, err := send(url, queue.DispatchTask{RunID: "run_1"}); err != nil || got.MCPURL != url || got.RunToken == "" {
		t.Errorf("run_1 = %+v, %v", got, err)
	}
	for name, c := range map[string]struct {
		url  string
		task queue.DispatchTask
	}{
		"no url":      {"", queue.DispatchTask{RunID: "run_1"}},
		"brokered":    {url, queue.DispatchTask{RunID: "run_1", EgressBroker: true}},
		"unknown run": {url, queue.DispatchTask{RunID: "run_x"}},
	} {
		if got, err := send(c.url, c.task); err != nil || got.RunID != c.task.RunID || got.MCPURL != "" || got.RunToken != "" {
			t.Errorf("%s = %+v, %v", name, got, err)
		}
	}
	// A queued child must not start once the person behind it is suspended.
	router.SetPrincipalSuspended("usr_token_h", true)
	defer router.SetPrincipalSuspended("usr_token_h", false)
	if got, err := send(url, queue.DispatchTask{RunID: "run_2"}); !errors.Is(err, asynq.SkipRetry) || got.RunID != "" {
		t.Errorf("suspended = %+v, %v", got, err)
	}
}

func TestMCPURL(t *testing.T) {
	for in, want := range map[string]string{"": "", "https://gw/mcp": "https://gw/mcp", "gw:8080/mcp": "", "ws://gw/mcp": ""} {
		t.Setenv("AEGIS_MCP_URL", in)
		if got := mcpURL(); got != want {
			t.Errorf("%q = %q", in, got)
		}
	}
}
