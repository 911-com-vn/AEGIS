// Package replay writes down what the earlier runs of an agent session did, for
// an engine that cannot open its own record of the session.
package replay

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/aegis/aegis/internal/factory/fence"
)

const (
	// maxChars bounds the history. The oldest entries go first.
	maxChars = 24_000
	// A long entry keeps its start and its end: a command ends with its exit status.
	entryHead = 1_600
	entryTail = 400
)

const intro = "You are going on with work that you started in an earlier session, and that session could not be opened again. " +
	"This is a replay of what was recorded of it, shortened, and not the session itself. " +
	"Do not repeat work that is already done, and check the files before you rely on it."

// Run is an earlier run of the session.
type Run struct {
	Title  string // what the run was for
	Events [][]byte
	// Cut is set when the events after these could not be read.
	Cut bool
}

type entry struct {
	kind string // "call", "result", "said" or "note"
	text string
}

// Render returns the history of runs, oldest first, fenced for a prompt, or ""
// when nothing was recorded.
func Render(runs []Run) string {
	var all []entry
	recorded := false
	for _, r := range runs {
		entries := entriesOf(r.Events)
		recorded = recorded || len(entries) > 0
		if r.Cut {
			entries = append(entries, entry{"note", "[the rest of this run could not be read]"})
		}
		all = append(append(all, entry{"note", "== " + r.Title}), entries...)
	}
	if !recorded {
		return ""
	}
	size, first := 0, len(all)
	for first > 0 {
		n := len([]rune(all[first-1].text)) + 1
		if size+n > maxChars {
			break
		}
		size += n
		first--
	}
	kept := all[first:]
	// A result says nothing without its call.
	for first > 0 && len(kept) > 0 && kept[0].kind == "result" {
		kept = kept[1:]
	}
	lines := make([]string, 0, len(kept)+1)
	if first > 0 {
		lines = append(lines, "[earlier history left out]")
	}
	for _, e := range kept {
		lines = append(lines, e.text)
	}
	return intro + "\n" + fence.Wrap("the replayed history", strings.Join(lines, "\n"))
}

func entriesOf(events [][]byte) []entry {
	type event struct {
		EventID  string          `json:"event_id"`
		Seq      int64           `json:"seq"`
		Type     string          `json:"type"`
		Kind     string          `json:"kind"`
		Tool     string          `json:"tool"`
		ToolName string          `json:"tool_name"`
		Input    string          `json:"input"`
		Command  string          `json:"command"`
		Output   string          `json:"output"`
		IsError  bool            `json:"is_error"`
		Text     string          `json:"text"`
		Line     string          `json:"line"`
		Detail   string          `json:"detail"`
		Error    string          `json:"error"`
		ExitCode *int            `json:"exit_code"`
		Messages json.RawMessage `json:"messages"`
	}
	parsed := make([]event, 0, len(events))
	seen := map[string]bool{}
	for _, raw := range events {
		var e event
		// A field of an unexpected shape must not hide the others.
		var shape *json.UnmarshalTypeError
		if err := json.Unmarshal(raw, &e); err != nil && !errors.As(err, &shape) {
			continue
		}
		if e.EventID != "" && seen[e.EventID] {
			continue
		}
		seen[e.EventID] = true
		parsed = append(parsed, e)
	}
	slices.SortStableFunc(parsed, func(a, b event) int { return cmp.Compare(a.Seq, b.Seq) })

	var out []entry
	var said strings.Builder
	lastSaid := ""
	flush := func() {
		text := strings.TrimSpace(said.String())
		said.Reset()
		// The final message is often reported twice.
		if text != "" && text != lastSaid {
			lastSaid = text
			out = append(out, entry{"said", "agent: " + clip(text)})
		}
	}
	add := func(kind, text string) {
		flush()
		out = append(out, entry{kind, clip(text)})
	}
	for _, e := range parsed {
		switch strings.TrimPrefix(e.Type, "run.") {
		case "output.delta", "output.chunk":
			said.WriteString(e.Text)
		case "stdout":
			if e.Line != "" {
				said.WriteString(e.Line + "\n")
			}
			if text := assistantText(e.Messages); text != "" {
				flush()
				said.WriteString(text)
				flush()
			}
		case "tool.invoked":
			add("call", fmt.Sprintf("agent called %s(%s)", cmp.Or(e.Tool, e.ToolName, "a tool"), cmp.Or(e.Input, e.Command)))
		case "tool.result":
			what := "result: "
			if e.IsError {
				what = "result (error): "
			}
			add("result", what+strings.TrimSpace(e.Output)+exit(e.ExitCode))
		case "note":
			if e.Kind == "tool_status" {
				add("result", "result: "+strings.TrimSpace(e.Detail+"\n"+e.Output)+exit(e.ExitCode))
			}
		case "completed", "finished", "failed", "cancelled":
			end := "== this run " + strings.TrimPrefix(e.Type, "run.")
			if e.Error != "" {
				end += ": " + e.Error
			}
			add("note", end+exit(e.ExitCode))
		}
	}
	flush()
	return out
}

func exit(code *int) string {
	if code == nil {
		return ""
	}
	return fmt.Sprintf(" (exit code %d)", *code)
}

func assistantText(raw json.RawMessage) string {
	var msgs []struct {
		Role    string `json:"role"`
		Content any    `json:"content"`
	}
	if json.Unmarshal(raw, &msgs) != nil {
		return ""
	}
	var parts []string
	for _, m := range msgs {
		if s, ok := m.Content.(string); ok && m.Role == "assistant" && s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n")
}

func clip(s string) string {
	r := []rune(strings.ToValidUTF8(s, ""))
	left := len(r) - entryHead - entryTail
	if left <= 0 {
		return string(r)
	}
	return fmt.Sprintf("%s\n[%d characters left out]\n%s", string(r[:entryHead]), left, string(r[len(r)-entryTail:]))
}
