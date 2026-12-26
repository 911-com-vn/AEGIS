package main

import (
	"context"
	"errors"
)

// The MCP policy gate uses approvals up through the store it is given, which in
// gatewayd is wrapped. Embedding does not carry Consume through, because
// approvalStoreWithPending does not have it.

func (s *cardHookedApprovalStore) Consume(ctx context.Context, id string) error {
	return consumeApproval(ctx, s.approvalStoreWithPending, id)
}

func (s *gateHookedApprovalStore) Consume(ctx context.Context, id string) error {
	return consumeApproval(ctx, s.approvalStoreWithPending, id)
}

func consumeApproval(ctx context.Context, store approvalStoreWithPending, id string) error {
	if c, ok := store.(interface {
		Consume(context.Context, string) error
	}); ok {
		return c.Consume(ctx, id)
	}
	return errors.New("this approval store cannot use approvals up; set AEGIS_PG_DSN")
}
