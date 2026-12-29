package stream

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// Misfit describes a malformed SSE/NATS frame using ONLY its event name and
// offending field paths — never copying payload values into logs (DF-22 / R42,
// inspired by Dify services/run_job/frames.py).
type Misfit struct {
	Event  string   `json:"event,omitempty"`
	Fields []string `json:"fields,omitempty"`
}

func (m *Misfit) Error() string {
	ev := m.Event
	if ev == "" {
		ev = "<unknown>"
	}
	if len(m.Fields) == 0 {
		return fmt.Sprintf("frame misfit for event %s", ev)
	}
	return fmt.Sprintf("frame misfit for event %s at fields [%s]", ev, strings.Join(m.Fields, ", "))
}

// ParsedFrame holds the validated structural fields of one event envelope.
type ParsedFrame struct {
	EventID     string          `json:"event_id"`
	RunID       string          `json:"run_id"`
	Seq         int64           `json:"seq"`
	Type        string          `json:"type"`
	WorkspaceID string          `json:"workspace_id,omitempty"`
	TaskID      string          `json:"task_id,omitempty"`
	Raw         json.RawMessage `json:"-"`
}

// ReadFrame parses one raw JSON event frame into a typed ParsedFrame.
// On schema mismatch it returns a value-free Misfit naming only the event
// type and dotted field paths so sensitive payload values are never logged.
func ReadFrame(raw []byte) (ParsedFrame, *Misfit) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ParsedFrame{}, &Misfit{Fields: []string{"<empty>"}}
	}
	var generic map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &generic); err != nil {
		return ParsedFrame{}, &Misfit{Fields: []string{"<json>"}}
	}
	eventName := peekString(generic["type"])
	if eventName == "" {
		eventName = peekString(generic["event"])
	}

	var pf ParsedFrame
	var bad []string

	if v, ok := generic["type"]; ok && len(bytes.TrimSpace(v)) > 0 {
		if err := json.Unmarshal(v, &pf.Type); err != nil {
			bad = append(bad, "type")
		}
	}
	if pf.Type == "" {
		bad = append(bad, "type")
	}
	if v, ok := generic["run_id"]; ok && len(bytes.TrimSpace(v)) > 0 {
		if err := json.Unmarshal(v, &pf.RunID); err != nil {
			bad = append(bad, "run_id")
		}
	}
	if pf.RunID == "" {
		bad = append(bad, "run_id")
	}
	if v, ok := generic["event_id"]; ok && len(bytes.TrimSpace(v)) > 0 {
		if err := json.Unmarshal(v, &pf.EventID); err != nil {
			bad = append(bad, "event_id")
		}
	}
	if v, ok := generic["seq"]; ok && len(bytes.TrimSpace(v)) > 0 {
		if err := json.Unmarshal(v, &pf.Seq); err != nil || pf.Seq < 0 {
			bad = append(bad, "seq")
		}
	}
	if v, ok := generic["workspace_id"]; ok && len(bytes.TrimSpace(v)) > 0 {
		if err := json.Unmarshal(v, &pf.WorkspaceID); err != nil {
			bad = append(bad, "workspace_id")
		}
	}
	if v, ok := generic["task_id"]; ok && len(bytes.TrimSpace(v)) > 0 {
		if err := json.Unmarshal(v, &pf.TaskID); err != nil {
			bad = append(bad, "task_id")
		}
	}

	if len(bad) > 0 {
		return ParsedFrame{}, &Misfit{Event: eventName, Fields: bad}
	}
	pf.Raw = append(json.RawMessage(nil), trimmed...)
	return pf, nil
}

func peekString(raw json.RawMessage) string {
	var s string
	if len(raw) == 0 {
		return ""
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	return s
}
