package main

import (
	"context"
	"testing"

	"github.com/aegis/aegis/cmd/gateway"
	"github.com/aegis/aegis/internal/capability"
)

func TestGate2ACPPermissionPreservesDestructiveRiskClass(t *testing.T) {
	store := &fakePermApprovalStore{}
	handleACPPermissionRequest(context.Background(), store, nil, nil, gateway.PermissionRequestPayload{
		RequestID:    "perm_dest_1",
		RunID:        "run_1",
		WorkspaceID:  "ws_1",
		NodeID:       "node_1",
		ToolTitle:    "DeleteProdDB",
		ToolKind:     "delete",
		RiskClass:    "destructive",
		ReplySubject: "aegis.v1.ws_1.run.run_1.permission.reply.perm_dest_1",
	})
	if len(store.created) != 1 {
		t.Fatalf("expected 1 created approval, got %d", len(store.created))
	}
	if store.created[0].RiskClass != capability.RiskDestructive {
		t.Fatalf("RiskDestructive was downgraded to %q", store.created[0].RiskClass)
	}
	if got := store.created[0].RiskClass; got == capability.RiskWriteLocal {
		t.Fatalf("destructive permission must never be downgraded to write.local")
	}
}
