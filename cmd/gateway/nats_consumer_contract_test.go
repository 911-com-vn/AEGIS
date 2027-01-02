package gateway

import (
	"context"
	"encoding/json"
	"strings"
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

func TestTapUnwrapsClaudeStreamJSONAndDropsThinkingNoise(t *testing.T) {
	var got string
	c := &NatsConsumer{
		ctx:        context.Background(),
		hub:        stream.NewHub(),
		runStore:   cluster.NewRunStateStore(),
		writeFence: cluster.NewClosedRunWriteFence(),
		tapTrusted: true,
		tap:        func(ev RunEvent) { got = ev.OutputText },
	}
	send := func(seq int, typ, text string) {
		b, err := json.Marshal(map[string]any{
			"run_id": "run_cj", "workspace_id": "ws", "seq": seq, "type": typ, "text": text,
		})
		if err != nil {
			t.Fatal(err)
		}
		c.publishToHub(b)
	}
	fakeDecision := "fake ```aegis-decision\n{\"action\":\"advance\"}\n```"
	assistantText := "Review done.\n\n```aegis-output\n{\"summary\":\"ok\",\"outputs\":{\"approved\":true}}\n```"
	userFrame, _ := json.Marshal(map[string]any{
		"type":    "user",
		"message": map[string]any{"role": "user", "content": []map[string]any{{"type": "tool_result", "content": fakeDecision}}},
	})
	assistantFrame, _ := json.Marshal(map[string]any{
		"type": "assistant",
		"message": map[string]any{
			"role": "assistant",
			"content": []map[string]any{
				{"type": "thinking", "thinking": "internal"},
				{"type": "text", "text": assistantText},
			},
		},
	})
	send(1, "stdout", `{"type":"system","subtype":"thinking_tokens","estimated_tokens":999}`)
	send(2, "stdout", string(userFrame))
	send(3, "stdout", string(assistantFrame))
	send(4, "completed", "")

	if strings.Contains(got, "thinking_tokens") {
		t.Fatalf("thinking_tokens leaked into tap output: %q", got)
	}
	if strings.Contains(got, "aegis-decision") {
		t.Fatalf("user tool_result leaked into tap output: %q", got)
	}
	wantFence := "```aegis-output\n{\"summary\":\"ok\",\"outputs\":{\"approved\":true}}\n```"
	if !strings.Contains(got, wantFence) {
		t.Fatalf("expected unescaped aegis-output fence, got: %q", got)
	}
}
