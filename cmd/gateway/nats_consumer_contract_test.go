package gateway

import (
	"context"
	"testing"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/stream"
)

// The shapes node-daemon puts agent output on the bus in. Each must reach the
// run-event tap, which is where factory stages read their result.
func TestTapReadsEveryNodeOutputShape(t *testing.T) {
	for name, event := range map[string]string{
		"claude stream-json text block":   `{"type":"run.output.delta","engine":"claude","text":"ANSWER"}`,
		"host CLI line":                   `{"type":"stdout","line":"ANSWER"}`,
		"deepseek delta line":             `{"type":"stdout","line":"ANSWER"}`,
		"acp message chunk":               `{"type":"run.output.delta","text":"ANSWER"}`,
		"object content and odd messages": `{"type":"stdout","text":"ANSWER","content":{"a":1},"messages":3}`,
		"turn event":                      `{"type":"stdout","engine":"codex","direction":"response","messages":[{"role":"user","content":"PROMPT"},{"role":"assistant","content":"ANSWER"}]}`,
	} {
		var got string
		c := &NatsConsumer{ctx: context.Background(), hub: stream.NewHub(), runStore: cluster.NewRunStateStore(),
			writeFence: cluster.NewClosedRunWriteFence(), tapTrusted: true,
			tap: func(ev RunEvent) { got = ev.OutputText }}
		c.publishToHub([]byte(`{"run_id":"run_1","workspace_id":"ws","seq":1,` + event[1:]))
		c.publishToHub([]byte(`{"run_id":"run_1","workspace_id":"ws","seq":2,"type":"completed"}`))
		if got != "ANSWER" && got != "ANSWER\n" {
			t.Errorf("%s: tap output = %q", name, got)
		}
	}
}
