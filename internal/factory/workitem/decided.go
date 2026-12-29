package workitem

import (
	"context"
	"strconv"
)

// Decision is something that was settled about a work item.
type Decision struct {
	Key                      string // the same each time the event is told
	Text, Reasoning, Context string
	By                       string
}

func (s *Service) svcDecided(ctx context.Context, wi WorkItem, d Decision) {
	// Agents read these entries, and a benchmark must stay unsolved for them.
	if s.cfg.OnDecision != nil && wi.Source != "benchmark" {
		s.cfg.OnDecision(ctx, wi, d)
	}
}

// svcOpenQuestion returns the question that an answer is for: the one it names,
// or the last one if nobody answered it yet.
func (s *Service) svcOpenQuestion(ctx context.Context, wiID, replyTo string) (string, error) {
	open := ""
	for after := int64(0); ; {
		msgs, err := s.cfg.Store.ListMessages(ctx, wiID, after, 200)
		if err != nil || len(msgs) == 0 {
			return open, err
		}
		for _, m := range msgs {
			after = m.ID
			switch m.MessageKind {
			case "question":
				open = m.Body
				if replyTo != "" && replyTo == strconv.FormatInt(m.ID, 10) {
					return open, nil
				}
			case "answer":
				open = ""
			}
		}
	}
}
