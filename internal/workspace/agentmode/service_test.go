package agentmode

import (
	"context"
	"testing"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/capability"
)

func TestFourPresetsReadonlyPlanGateAndDestructiveApproval(t *testing.T) {
	ctx := context.Background()
	broker := NewMemoryApprovalBroker()
	svc := NewService(Config{Approvals: broker})
	p := auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}}

	// chat/plan are readonly: any write to worktree is denied.
	for _, mode := range []string{ModeChat, ModePlan} {
		_, err := svc.Evaluate(ctx, ActionRequest{
			Mode: mode, Principal: p, WorkspaceID: "ws_a",
			Risk: capability.RiskWriteLocal, Scope: "git.write",
		})
		if err != ErrWorktreeWriteDenied {
			t.Fatalf("mode %s must block worktree writes: %v", mode, err)
		}
	}
	// chat readonly read allowed.
	task, dec, err := svc.PrepareDispatch(ctx, ActionRequest{
		Mode: ModeChat, Principal: p, WorkspaceID: "ws_a", Risk: capability.RiskRead,
	})
	if err != nil || dec.Profile != ProfileReadonly || task.Profile != ProfileReadonly || task.Lane != "fast" {
		t.Fatalf("chat: task=%+v dec=%+v err=%v", task, dec, err)
	}
	// plan requires artifact plan + gate, stops readonly.
	_, err = svc.Evaluate(ctx, ActionRequest{
		Mode: ModePlan, Principal: p, WorkspaceID: "ws_a", Risk: capability.RiskRead, HasPlanArtifact: false,
	})
	if err != ErrPlanArtifactRequired {
		t.Fatalf("plan without artifact must fail: %v", err)
	}
	_, dec, err = svc.PrepareDispatch(ctx, ActionRequest{
		Mode: ModePlan, Principal: p, WorkspaceID: "ws_a", Risk: capability.RiskRead, HasPlanArtifact: true,
	})
	if err != nil || dec.Profile != ProfileReadonly || dec.Gate != GatePlan || !dec.Allowed {
		t.Fatalf("plan: %+v err=%v", dec, err)
	}
	// build: routine local write allowed; write.shared/destructive via broker.
	dec, err = svc.Evaluate(ctx, ActionRequest{
		Mode: ModeBuild, Principal: p, WorkspaceID: "ws_a", Risk: capability.RiskWriteLocal,
	})
	if err != nil || !dec.Allowed || dec.Profile != ProfileB {
		t.Fatalf("build local: %+v err=%v", dec, err)
	}
	dec, err = svc.Evaluate(ctx, ActionRequest{
		Mode: ModeBuild, Principal: p, WorkspaceID: "ws_a", Risk: capability.RiskWriteShared, Scope: "git.push",
	})
	if err != nil || dec.ApprovalID == "" || !dec.RequiresApproval || dec.Allowed {
		t.Fatalf("build write.shared must require approval: %+v err=%v", dec, err)
	}
	stored, err := broker.Get(ctx, dec.ApprovalID)
	if err != nil || stored.RiskClass != capability.RiskWriteShared || stored.State != capability.ApprovalPending {
		t.Fatalf("broker approval: %+v err=%v", stored, err)
	}
	// auto: sandbox + hard budget; routine write allowed, destructive blocked.
	task, dec, err = svc.PrepareDispatch(ctx, ActionRequest{
		Mode: ModeAuto, Principal: p, WorkspaceID: "ws_a", Risk: capability.RiskWriteLocal,
	})
	if err != nil || dec.Isolation != IsolationSandbox || dec.Profile != ProfileB ||
		dec.BudgetCapTenths <= 0 || task.Isolation != IsolationSandbox {
		t.Fatalf("auto: task=%+v dec=%+v err=%v", task, dec, err)
	}
	dec, err = svc.Evaluate(ctx, ActionRequest{
		Mode: ModeAuto, Principal: p, WorkspaceID: "ws_a", Risk: capability.RiskDestructive, Scope: "db.drop_table",
	})
	if err != nil || dec.ApprovalID == "" || !dec.RequiresApproval || dec.Allowed {
		t.Fatalf("auto destructive MUST still require approval (S4/S7): %+v err=%v", dec, err)
	}
	stored, _ = broker.Get(ctx, dec.ApprovalID)
	if stored.RiskClass != capability.RiskDestructive || stored.State != capability.ApprovalPending {
		t.Fatalf("destructive approval missing: %+v", stored)
	}
}
