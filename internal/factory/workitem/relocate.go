package workitem

import (
	"context"
	"fmt"
)

// Relocation is what the caller of Relocate decided.
type Relocation struct {
	// Lost are the runs that end because their node was given up.
	Lost []StageRun
	Why  string
	// Event says on the item what happened, with this payload.
	Event   string
	Payload map[string]any
}

// Relocate changes where a work item runs. decide is called in the transaction
// that holds the item (TxFromContext) and does its own writes there. The runs it
// names end as lost, and what they did is started again, which uses up no
// attempt.
func (s *Service) Relocate(ctx context.Context, id, actorType, actorID string, decide func(ctx context.Context, wi WorkItem, runs []StageRun) (Relocation, error)) error {
	return s.withWorkItemTx(ctx, func(ctx context.Context) error {
		wi, err := s.cfg.Store.Lock(ctx, id)
		if err != nil {
			return err
		}
		if wi.State == StateDone || wi.State == StateCancelled || wi.State == StateFailed {
			return ErrWorkItemTerminal
		}
		runs, err := s.cfg.Store.ListStageRuns(ctx, id)
		if err != nil {
			return err
		}
		d, err := decide(ctx, wi, runs)
		if err != nil {
			return err
		}
		if d.Event != "" {
			if _, err := s.svcAppendEvent(ctx, id, d.Event, actorType, actorID, "", "", "", d.Payload); err != nil {
				return err
			}
			s.svcAudit(ctx, wi, actorID, d.Event, "", "ok", d.Why)
		}
		for _, r := range d.Lost {
			claimed, err := s.cfg.Store.ClaimStageRunTerminal(ctx, r.ID, "failed", "", nil, ErrNodeLost, d.Why)
			if err != nil {
				return err
			}
			if claimed == nil {
				return fmt.Errorf("run %s ended meanwhile", r.RunID)
			}
		}
		if len(d.Lost) == 0 {
			return nil
		}
		return s.advance(ctx, id)
	})
}

// LiveRuns are the runs that an agent works on or that wait for a node.
func LiveRuns(runs []StageRun) []StageRun {
	var out []StageRun
	for _, r := range runs {
		if (r.State == "queued" || r.State == "running") && r.Purpose != PurposeTournament && r.Purpose != purposeGroupReview {
			out = append(out, r)
		}
	}
	return out
}

// FilesFrom tells which runs left the files that the next stage starts from:
// base, the last one that ended on its own (nil when none did), and the finished
// attempts of a Best-of-N stage that is still going on, one of which may win.
func FilesFrom(runs []StageRun) (base *StageRun, attempts []StageRun) {
	kept := keptAttempts(runs)
	for i, r := range runs {
		switch {
		case r.Kind != KindStage:
		case kept[r.ID] != nil:
			base = kept[r.ID]
		case r.Purpose == "" && (r.State == "completed" || r.ErrorCode == errNeedsInput):
			base = &runs[i]
		case r.Purpose == PurposeTournament && r.State == "running":
			for _, a := range tournamentAttempts(runs, r.ID) {
				if a.State == "completed" {
					attempts = append(attempts, a)
				}
			}
		}
	}
	return base, attempts
}
