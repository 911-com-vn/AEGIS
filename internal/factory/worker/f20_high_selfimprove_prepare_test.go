package worker

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/selfimprove"
)

func f20ImproveSnap() definition.Snapshot {
	return testSnap(map[string]string{
		"factory.yaml": "schemaVersion: \"0.2.0\"\nname: test-factory\nrepositories: []\nx-aegis:\n  engine: claude\n  model: local-model\n  isolation: gvisor\n  egressBroker: { enabled: false }\n",
	})
}

func f20ImproveService(t *testing.T) *Service {
	t.Helper()
	priv, _, err := GenerateWorkloadKey()
	if err != nil {
		t.Fatal(err)
	}
	return &Service{
		WorkspaceMode:        "cloud",
		SovereignLocalModels: map[string]bool{"local-model": true},
		WorkloadTokenIssuer:  NewWorkloadTokenIssuer(priv, 30*time.Minute, "aegis-gateway", "aegis-egress-broker"),
	}
}

func TestF20F1PrepareImprovementEnforcesFloor(t *testing.T) {
	svc := f20ImproveService(t)
	out, err := svc.PrepareImprovement(context.Background(), selfimprove.PrepareInput{
		RunID: "run_improve_1", TaskID: "imp_1", WorkspaceID: "ws_1", PrincipalID: "agt_builder",
		FactoryID: "fac_1", WorkerName: "self_improve", Snapshot: f20ImproveSnap(),
		Engine: "claude", Model: "local-model", Profile: "readonly",
	})
	if err != nil {
		t.Fatalf("PrepareImprovement: %v", err)
	}
	if !out.EgressBroker {
		t.Fatal("improvement run must always enable the egress broker")
	}
	if out.WorkloadToken == "" {
		t.Fatal("workload token missing")
	}
	if out.Isolation != IsolationGVisor {
		t.Fatalf("isolation = %q, want gvisor floor even though payload asked container", out.Isolation)
	}
	if out.Profile != "readonly" {
		t.Fatalf("profile = %q", out.Profile)
	}
	if !strings.HasPrefix(out.WorkerInvocationID, "winv_") {
		t.Fatalf("worker invocation id = %q", out.WorkerInvocationID)
	}
	if !stringInSlice(out.RunnerLabels, "isolation:gvisor") {
		t.Fatalf("runner labels = %v", out.RunnerLabels)
	}
}

func TestF20F1PrepareImprovementSovereignAndReadonlyFailClosed(t *testing.T) {
	svc := f20ImproveService(t)
	svc.WorkspaceMode = "sovereign"
	// Cloud model outside the sovereign local registry is rejected.
	if _, err := svc.PrepareImprovement(context.Background(), selfimprove.PrepareInput{
		RunID: "run_1", TaskID: "imp_1", WorkspaceID: "ws_1", PrincipalID: "agt_b",
		FactoryID: "fac_1", WorkerName: "self_improve", Snapshot: f20ImproveSnap(),
		Engine: "claude", Model: "cloud-model",
	}); reqErrorCode(err) != ErrSovereignCloudRouteDenied {
		t.Fatalf("sovereign cloud route = %v", err)
	}
	// Non-readonly profile cannot be requested by agent guidance.
	if _, err := svc.PrepareImprovement(context.Background(), selfimprove.PrepareInput{
		RunID: "run_1", TaskID: "imp_1", WorkspaceID: "ws_1", PrincipalID: "agt_b",
		FactoryID: "fac_1", WorkerName: "self_improve", Snapshot: f20ImproveSnap(),
		Engine: "claude", Model: "local-model", Profile: "full-access",
	}); reqErrorCode(err) != ErrProfileUnsupported {
		t.Fatalf("unsafe profile = %v", err)
	}
	// Engine without readonly support is rejected when readonly is requested.
	if _, err := svc.PrepareImprovement(context.Background(), selfimprove.PrepareInput{
		RunID: "run_1", TaskID: "imp_1", WorkspaceID: "ws_1", PrincipalID: "agt_b",
		FactoryID: "fac_1", WorkerName: "self_improve", Snapshot: f20ImproveSnap(),
		Engine: "mock", Model: "local-model", Profile: "readonly",
	}); reqErrorCode(err) != ErrProfileUnsupported {
		t.Fatalf("readonly-unsupported engine = %v", err)
	}
	// No workload token issuer => egress broker boundary unavailable => deny.
	svc.WorkloadTokenIssuer = nil
	if _, err := svc.PrepareImprovement(context.Background(), selfimprove.PrepareInput{
		RunID: "run_1", TaskID: "imp_1", WorkspaceID: "ws_1", PrincipalID: "agt_b",
		FactoryID: "fac_1", WorkerName: "self_improve", Snapshot: f20ImproveSnap(),
		Engine: "claude", Model: "local-model",
	}); reqErrorCode(err) != ErrBrokerPolicyDenied {
		t.Fatalf("missing issuer = %v", err)
	}
	// Missing snapshot fails closed.
	svc2 := f20ImproveService(t)
	if _, err := svc2.PrepareImprovement(context.Background(), selfimprove.PrepareInput{
		RunID: "run_1", TaskID: "imp_1", WorkspaceID: "ws_1", PrincipalID: "agt_b",
		FactoryID: "fac_1", WorkerName: "self_improve", Snapshot: definition.Snapshot{},
		Engine: "claude",
	}); reqErrorCode(err) != ErrSnapshotMissing {
		t.Fatalf("missing snapshot = %v", err)
	}
}
