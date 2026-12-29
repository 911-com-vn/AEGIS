package redact

import (
	"strings"
)

// ModerationAction matches Dify's streaming output moderation actions (DF-16).
type ModerationAction string

const (
	ModerationActionAllow        ModerationAction = "allow"
	ModerationActionRedact       ModerationAction = "redact"
	ModerationActionDirectOutput ModerationAction = "direct_output"
)

// ModerationResult is returned by an OutputEvaluator for one pending segment.
type ModerationResult struct {
	Flagged        bool
	Action         ModerationAction
	Replacement    string // used for redact (segment) or direct_output (whole answer)
	PresetResponse string // optional alias for direct_output
}

// OutputEvaluator evaluates one non-empty unchecked text segment.
type OutputEvaluator func(segment string) (ModerationResult, error)

// DefaultStreamModerationBufferBytes is the segment threshold before running
// the evaluator on streamed output.
const DefaultStreamModerationBufferBytes = 256

// StreamModerator owns sequential, lock-free output checks on a single SSE
// response consumer goroutine (DF-16, inspired by Dify OutputModeration).
//
// Invariants:
//   - Only newly buffered segments are evaluated; already checked bytes are never re-run.
//   - DIRECT_OUTPUT replaces the entire answer and stops further evaluation.
//   - Evaluator errors latch permanently and are never retried by Finalize.
type StreamModerator struct {
	BufferSize int
	Evaluator  OutputEvaluator

	buffer        strings.Builder
	answer        strings.Builder
	checkedLength int
	finalOutput   *string
	streamed      bool
	finished      bool
	latchedErr    error
}

// NewStreamModerator builds a lock-free moderator using default Redact when eval is nil.
func NewStreamModerator(bufferSize int, eval OutputEvaluator) *StreamModerator {
	if bufferSize <= 0 {
		bufferSize = DefaultStreamModerationBufferBytes
	}
	if eval == nil {
		eval = DefaultRedactEvaluator
	}
	return &StreamModerator{
		BufferSize: bufferSize,
		Evaluator:  eval,
	}
}

// DefaultRedactEvaluator applies internal/redact.Redact to each segment.
func DefaultRedactEvaluator(segment string) (ModerationResult, error) {
	out, n := Redact(segment)
	if n == 0 {
		return ModerationResult{Flagged: false, Action: ModerationActionAllow}, nil
	}
	return ModerationResult{
		Flagged:     true,
		Action:      ModerationActionRedact,
		Replacement: out,
	}, nil
}

// DirectOutput reports whether a checked segment replaced the entire answer.
func (m *StreamModerator) DirectOutput() bool {
	return m.finalOutput != nil
}

// Append buffers unchecked streamed text and returns either newly approved
// text or a full-answer replacement when DIRECT_OUTPUT triggers.
func (m *StreamModerator) Append(token string) (approved string, fullReplacement *string, err error) {
	return m.AppendWithPrefix(token, "")
}

// AppendWithPrefix seeds already-verified text when resuming a stream.
func (m *StreamModerator) AppendWithPrefix(token, prefix string) (approved string, fullReplacement *string, err error) {
	if m.latchedErr != nil {
		return "", nil, m.latchedErr
	}
	if m.finished || m.finalOutput != nil {
		return "", nil, nil
	}
	if !m.streamed {
		m.streamed = true
		m.buffer.WriteString(prefix)
		m.answer.WriteString(prefix)
		m.checkedLength = len(prefix)
	}
	m.buffer.WriteString(token)
	raw := m.buffer.String()
	pending := raw[m.checkedLength:]
	if len(pending) < m.BufferSize {
		return "", nil, nil
	}
	repl, err := m.checkPending(pending)
	if err != nil {
		return "", nil, err
	}
	if repl != nil {
		return "", repl, nil
	}
	return pending, nil, nil
}

// Finalize checks only the remaining unchecked tail on stream completion.
// If completion differs from the buffered stream (and is not an extension),
// the new completion content is evaluated in bounded segments.
func (m *StreamModerator) Finalize(completion string) (answer string, flagged bool, err error) {
	if m.latchedErr != nil {
		return "", false, m.latchedErr
	}
	if m.finalOutput != nil {
		return *m.finalOutput, true, nil
	}
	if m.finished {
		ans := m.answer.String()
		return ans, ans != completion, nil
	}
	raw := m.buffer.String()
	ans := m.answer.String()
	if m.streamed && completion != raw && completion != ans {
		if strings.HasPrefix(completion, raw) {
			m.buffer.WriteString(completion[len(raw):])
		} else {
			m.streamed = false
		}
	}
	if m.streamed {
		cur := m.buffer.String()
		pending := cur[m.checkedLength:]
		if pending != "" {
			repl, err := m.checkPending(pending)
			if err != nil {
				return "", false, err
			}
			flagged = repl != nil
		}
	} else {
		m.buffer.Reset()
		m.buffer.WriteString(completion)
		m.answer.Reset()
		m.checkedLength = 0
		segSize := m.BufferSize
		if segSize <= 0 {
			segSize = DefaultStreamModerationBufferBytes
		}
		for m.checkedLength < len(completion) && m.finalOutput == nil {
			end := m.checkedLength + segSize
			if end > len(completion) {
				end = len(completion)
			}
			repl, err := m.checkPending(completion[m.checkedLength:end])
			if err != nil {
				return "", false, err
			}
			if repl != nil {
				flagged = true
			}
		}
	}
	m.finished = true
	finalAns := m.answer.String()
	return finalAns, flagged || finalAns != completion, nil
}

func (m *StreamModerator) checkPending(segment string) (*string, error) {
	res, err := m.Evaluator(segment)
	if err != nil {
		m.latchedErr = err
		return nil, err
	}
	m.checkedLength += len(segment)
	if !res.Flagged || res.Action == ModerationActionAllow {
		m.answer.WriteString(segment)
		return nil, nil
	}
	if res.Action == ModerationActionDirectOutput {
		preset := res.PresetResponse
		if preset == "" {
			preset = res.Replacement
		}
		cp := preset
		m.finalOutput = &cp
		m.answer.Reset()
		m.answer.WriteString(preset)
		return &cp, nil
	}
	m.answer.WriteString(res.Replacement)
	ans := m.answer.String()
	return &ans, nil
}
