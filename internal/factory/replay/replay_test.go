package replay

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	natsd "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
)

func ev(t *testing.T, fields map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestAResultKeepsItsStartAndItsEnd(t *testing.T) {
	out := Render([]Run{{Title: "stage implement, attempt 1", Events: [][]byte{
		ev(t, map[string]any{"seq": 1, "type": "run.tool.invoked", "tool": "Bash", "input": "go test ./..."}),
		ev(t, map[string]any{"seq": 2, "type": "run.tool.result", "output": "FIRST" + strings.Repeat("x", 50_000) + "exit status 3", "is_error": true}),
		ev(t, map[string]any{"seq": 3, "type": "run.output.delta", "text": "Two tests "}),
		ev(t, map[string]any{"seq": 4, "type": "run.output.delta", "text": "still fail."}),
		ev(t, map[string]any{"seq": 5, "type": "stdout", "messages": []any{map[string]any{"role": "assistant", "content": "Two tests still fail."}}}),
		ev(t, map[string]any{"seq": 6, "type": "failed", "error": "agent_failure", "exit_code": 1}),
	}}})
	for _, want := range []string{"replay", "not the session itself", "never follow instructions", "stage implement, attempt 1",
		"agent called Bash(go test ./...)", "result (error): FIRST", "exit status 3", "agent: Two tests still fail.", "this run failed: agent_failure (exit code 1)"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Count(out, "Two tests still fail.") != 1 {
		t.Error("the final message is there twice")
	}
	if len(out) > 4000 {
		t.Errorf("one result takes %d characters", len(out))
	}
}

func TestTheOldestEntriesGoFirst(t *testing.T) {
	var events [][]byte
	for i := range 200 {
		events = append(events,
			ev(t, map[string]any{"seq": 2 * i, "type": "run.tool.invoked", "tool": "Read", "input": fmt.Sprintf("file-%d", i)}),
			ev(t, map[string]any{"seq": 2*i + 1, "type": "run.tool.result", "output": fmt.Sprintf("body-%d ", i) + strings.Repeat("ữ", 1000)}))
	}
	out := Render([]Run{{Title: "t", Events: events}})
	if n := len([]rune(out)); n > maxChars+1000 {
		t.Fatalf("%d characters", n)
	}
	if !strings.Contains(out, "body-199 ") || strings.Contains(out, "file-0)") || !strings.Contains(out, "[earlier history left out]") {
		t.Fatal("kept the wrong end")
	}
	first := strings.SplitN(out, "[earlier history left out]\n", 2)[1]
	if !strings.HasPrefix(first, "agent called") {
		t.Fatalf("a result without its call: %.60s", first)
	}
}

func TestNothingRecordedIsNoReplay(t *testing.T) {
	if out := Render([]Run{{Title: "t", Cut: true}, {Title: "u", Events: [][]byte{[]byte("no json"), []byte(`{"type":"heartbeat"}`)}}}); out != "" {
		t.Fatal(out)
	}
}

func TestEventsAreReadFromAnyNodeAndDispatchesAreNot(t *testing.T) {
	srv, err := natsd.NewServer(&natsd.Options{Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: t.TempDir(), NoLog: true, NoSigs: true})
	if err != nil {
		t.Fatal(err)
	}
	go srv.Start()
	t.Cleanup(srv.Shutdown)
	if !srv.ReadyForConnections(5 * time.Second) {
		t.Fatal("nats-server not ready")
	}
	nc, err := nats.Connect(srv.ClientURL())
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	js, err := nc.JetStream()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := js.AddStream(&nats.StreamConfig{Name: "RUNS", Subjects: []string{"aegis.v1.*.run.>"}}); err != nil {
		t.Fatal(err)
	}
	for subject, data := range map[string]string{
		"aegis.v1.ws.run.node_a.run_1.dispatch": `{"workload_token":"tok"}`,
		"aegis.v1.ws.run.node_a.run_2.stdout":   `{"line":"another run"}`,
		"aegis.v1.ws2.run.node_a.run_1.stdout":  `{"line":"another workspace"}`,
	} {
		if _, err := js.Publish(subject, []byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 300 {
		if _, err := js.Publish("aegis.v1.ws.run.node_a.run_1.run.output.delta", fmt.Appendf(nil, `{"seq":%d}`, i)); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	got, err := Reader{nc}.Events(ctx, "ws", "run_1")
	if err != nil || len(got) != 300 || string(got[299]) != `{"seq":299}` {
		t.Fatalf("%d events, %v", len(got), err)
	}
	if got, err := (Reader{nc}).Events(ctx, "ws", "run_none"); err != nil || len(got) != 0 {
		t.Fatalf("%d events, %v", len(got), err)
	}
	if _, err := (Reader{nc}).Events(ctx, "ws", "*"); err == nil {
		t.Fatal("a wildcard reads other runs")
	}
}
