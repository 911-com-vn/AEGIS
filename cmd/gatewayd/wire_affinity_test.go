package main

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/queue"
)

type slowNode struct{ began chan string }

func (s slowNode) PublishDispatch(_ context.Context, node string, _ queue.DispatchTask) error {
	s.began <- node
	time.Sleep(100 * time.Millisecond)
	return nil
}

// Two gateways take the attempts of one bestOf stage from the queue at once.
func TestAttemptsStayOnOneNodeAcrossGateways(t *testing.T) {
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		dsn = os.Getenv("AEGIS_PG_DSN")
	}
	if dsn == "" {
		t.Skip("AEGIS_TEST_PG / AEGIS_PG_DSN not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	spy := slowNode{make(chan string, 2)}
	var item string
	// Each gateway would choose another node.
	gateway := func(node string) *queue.DispatchHandler {
		pool, err := pgxpool.New(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		if item == "" {
			wi, _, err := workitem.NewPostgresStore(pool).CreateIdempotent(ctx, workitem.WorkItem{
				FactoryID: "fac_01J00000000000000000000000", WorkspaceID: "ws_test", DefinitionSnapshotID: "fdef_01J00000000000000000000000",
				Source: "api", Title: "t", Body: "b", CreatedBy: "usr_test", State: workitem.StateBlocked,
			})
			if err != nil {
				t.Fatal(err)
			}
			item = wi.ID
			t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM work_items WHERE id = $1`, item) })
		}
		reg := cluster.NewRegistry()
		for _, id := range []string{"node_a", "node_b"} {
			reg.Register(id, time.Now())
			if id != node {
				st, _ := reg.Get(id)
				st.ActiveLoad = 5
				reg.Upsert(st)
			}
		}
		return queue.NewDispatchHandler(cluster.NewDispatcher(reg), spy).WithAffinity(newNodeAffinity(pool), nil)
	}
	done := make(chan error, 2)
	send := func(h *queue.DispatchHandler, slot string) {
		body, _ := json.Marshal(queue.DispatchTask{PrincipalID: "usr_a", RunID: "run_" + slot, Engine: "claude",
			Context: map[string]any{"work_item_id": item, "kind": "stage", "branch_slot": slot}})
		done <- h.ProcessTask(ctx, asynq.NewTask(queue.TypeName, body))
	}
	a, b := gateway("node_a"), gateway("node_b")
	go send(a, "attempt-1")
	first := <-spy.began
	go send(b, "attempt-2")
	for i := 0; i < 2; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if second := <-spy.began; first != second {
		t.Fatalf("attempts ran on %s and %s", first, second)
	}
}
