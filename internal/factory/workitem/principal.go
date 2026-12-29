package workitem

import "context"

// unattended are the creators of work that no person or agent asked for.
var unattended = map[string]bool{"usr_automation": true, "usr_webhook": true}

// svcRunsAs replaces the creator of unattended work by the account that its
// automation or factory names. Everything the item does counts for its creator.
func (s *Service) svcRunsAs(ctx context.Context, in *CreateInput) error {
	if s.cfg.RunsAs == nil || !unattended[in.CreatedBy] {
		return nil
	}
	automationID, _ := in.SourceRef["automation_id"].(string)
	id, err := s.cfg.RunsAs(ctx, in.FactoryID, automationID)
	if err == nil && id != "" {
		in.CreatedBy = id
	}
	return err
}

// svcStopBlocked stops an item whose creator may not run work any more, and says
// whether it did. A person sends the item on once the reason is gone.
func (s *Service) svcStopBlocked(ctx context.Context, wi *WorkItem, stage, decisionID, actorID string) (bool, error) {
	if s.cfg.PrincipalBlocked == nil {
		return false, nil
	}
	why, err := s.cfg.PrincipalBlocked(ctx, wi.CreatedBy)
	if err != nil || why == "" {
		return false, err
	}
	svcClearPending(wi)
	return true, s.svcTransition(ctx, wi, "", StateBlocked, why, stage, decisionID, "system", actorID, map[string]any{"principal_id": wi.CreatedBy})
}
