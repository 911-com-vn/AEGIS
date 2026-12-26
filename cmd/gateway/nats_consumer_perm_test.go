package gateway

import (
	"context"
	"testing"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/stream"
)

func TestNatsConsumerPermissionRequestAndClosedRunWriteFence(t *testing.T) {
	var gotReq PermissionRequestPayload
	var hadDeadline bool
	SetPermissionRequestHandler(func(ctx context.Context, req PermissionRequestPayload) {
		gotReq = req
		_, hadDeadline = ctx.Deadline()
	})
	defer SetPermissionRequestHandler(nil)

	rs := cluster.NewRunStateStore()
	c := &NatsConsumer{
		ctx:        context.Background(),
		hub:        stream.NewHub(),
		runStore:   rs,
		writeFence: cluster.NewClosedRunWriteFence(),
	}

	// 1. Valid permission request routes to PermissionRequestHandler with bounded timeout ctx.
	c.publishToHub([]byte(`{
		"request_id":"perm_123",
		"run_id":"run_acp_1",
		"workspace_id":"ws_1",
		"node_id":"node_1",
		"tool_title":"Bash",
		"reply_subject":"aegis.v1.ws_1.run.run_acp_1.permission.reply.perm_123"
	}`))
	if gotReq.RequestID != "perm_123" || gotReq.ToolTitle != "Bash" || !hadDeadline {
		t.Fatalf("expected PermissionRequestPayload with deadline, got %+v deadline=%v", gotReq, hadDeadline)
	}
	if _, ok := rs.Record("run_acp_1"); ok {
		t.Fatalf("permission request should not mutate runStore")
	}

	// 2. Forged / wildcard reply_subject MUST be rejected cleanly.
	forgedPayloads := []string{
		`{"request_id":"perm_bad1","run_id":"run_acp_1","workspace_id":"ws_1","reply_subject":"aegis.v1.ws_1.run.other.permission.reply.perm_bad1"}`,
		`{"request_id":"perm_bad2","run_id":"run_acp_1","workspace_id":"*","reply_subject":"aegis.v1.*.run.run_acp_1.permission.reply.perm_bad2"}`,
		`{"request_id":"perm_bad3","run_id":"run_acp_1","workspace_id":"ws_1","reply_subject":"aegis.v1.ws_1.run.run_acp_1.permission.reply.>"}`,
	}
	for _, raw := range forgedPayloads {
		gotReq = PermissionRequestPayload{}
		c.publishToHub([]byte(raw))
		if gotReq.RequestID != "" {
			t.Fatalf("forged permission request %s should have been rejected, got %+v", raw, gotReq)
		}
	}

	// 3. Real accumulated status folding + terminal write fence.
	c.publishToHub([]byte(`{"run_id":"run_done_1","task_id":"tsk_1","workspace_id":"ws_1","type":"stdout","seq":1,"line":"starting"}`))
	if st, ok := rs.Get("run_done_1"); !ok || st != cluster.RunRunning {
		t.Fatalf("expected RUNNING, got %q (ok=%v)", st, ok)
	}
	c.publishToHub([]byte(`{"run_id":"run_done_1","task_id":"tsk_1","workspace_id":"ws_1","type":"completed","seq":5}`))
	if st, ok := rs.Get("run_done_1"); !ok || st != cluster.RunCompleted {
		t.Fatalf("expected COMPLETED, got %q (ok=%v)", st, ok)
	}
	c.publishToHub([]byte(`{"run_id":"run_done_1","task_id":"tsk_1","workspace_id":"ws_1","type":"stdout","seq":6,"line":"late output"}`))
	if st, _ := rs.Get("run_done_1"); st != cluster.RunCompleted {
		t.Fatalf("expected write fence to preserve COMPLETED, got %q", st)
	}
}

func TestCancelledEventClosesRunAndReachesTap(t *testing.T) {
	rs := cluster.NewRunStateStore()
	var got RunEvent
	c := &NatsConsumer{
		ctx: context.Background(), hub: stream.NewHub(), runStore: rs,
		writeFence: cluster.NewClosedRunWriteFence(),
		tap:        func(ev RunEvent) { got = ev }, tapTrusted: true,
	}
	c.publishToHub([]byte(`{"run_id":"run_x","workspace_id":"ws_1","type":"stdout","seq":1,"line":"working"}`))
	c.publishToHub([]byte(`{"run_id":"run_x","workspace_id":"ws_1","type":"cancelled","seq":2,"status":"CANCELLED"}`))
	if st, _ := rs.Get("run_x"); st != cluster.RunCancelled {
		t.Fatalf("status = %q, want CANCELLED", st)
	}
	if !got.Terminal || got.State != "cancelled" || got.ErrCode != "run_cancelled" {
		t.Fatalf("tap event = %+v", got)
	}
}
