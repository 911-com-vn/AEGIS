package worker

import (
	"context"

	"github.com/aegis/aegis/internal/factory/workitem"
)

// Preview resolves a stage exactly as Prepare does, but records no snapshot or
// invocation, spends no budget and mints no token. Used by dry runs.
func (s *Service) Preview(ctx context.Context, req workitem.StageRequest) (workitem.PreparedInvocation, error) {
	dry := *s
	dry.Store, dry.Budget = nil, nil
	if s.WorkloadTokenIssuer != nil {
		dry.WorkloadTokenIssuer = func(string, string, string, string) (string, string, error) { return "", "", nil }
	}
	return dry.Prepare(ctx, req)
}
