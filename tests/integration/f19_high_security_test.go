// tests/integration/f19_high_security_test.go — regression coverage for F19-F1..F5
// security findings across the integrated workitem, integration, and router stack.
package integration

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
)

func TestF19HighEndToEndConfusedDeputyAndCrossWorkspaceMergeBlocked(t *testing.T) {
	files := wifBlueprintFiles()
	snapA := wifSnapshot(wifSnapshotID, files)
	snapB := wifSnapshot("fdef_01J00000000000000000000002", files)
	snapB.FactoryID = "fac_01J00000000000000000000002"
	snapB.WorkspaceID = "ws_b"

	wiStore := newWIFStore()
	wiStore.addFactory(definition.Factory{
		ID: wifFactoryID, WorkspaceID: wifWorkspace, Name: "Fac A",
		Alias: "fac-a", Source: "managed", SyncMode: "manual",
		DefinitionID: wifSnapshotID, CreatedBy: "usr_a",
	})
	wiStore.addFactory(definition.Factory{
		ID: snapB.FactoryID, WorkspaceID: "ws_b", Name: "Fac B",
		Alias: "fac-b", Source: "managed", SyncMode: "manual",
		DefinitionID: snapB.ID, CreatedBy: "usr_b",
	})
	wiStore.addSnapshot(snapA)
	wiStore.addSnapshot(snapB)

	outbound := &f19CapturedHTTP{}
	reg := integration.NewRegistry(&integration.OutboundHTTP{Transport: outbound}, nil)
	deliveries := integration.NewMemoryDeliveryStore()
	replies := integration.NewMemoryReplyStore()
	fanout := &integration.ReplyFanout{Store: replies, Registry: reg, Admission: integration.NewAdmission(10, time.Second)}
	sink := &integration.Sink{Fanout: fanout, Deliveries: deliveries}

	svc := workitem.NewService(workitem.Config{
		Store: wiStore, Factory: &wifFactoryReader{store: wiStore},
		Enqueuer: &wifEnqueuer{}, Budget: newWIFBudget(),
		Approvals: newWIFApprovals(), Ledger: &wifLedger{},
		ReplySink: sink,
		Now:       func() time.Time { return time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC) },
	})

	idp := auth.NewMockProvider([]byte("f19-high-e2e-secret-32-bytes!!!"), "test-issuer", "aegis-test")
	app := fiber.New()
	router.RegisterWorkItemRoutes(router.NewAPIGroup(app, idp, audit.NoopLedger{}), svc, nil)
	mcpReg := router.NewF6MCPRegistry(router.RunTools{})
	router.RegisterWorkItemMCPTools(mcpReg, svc)
	router.RegisterMCPToolRoutesWithPolicy(app, idp, mcpReg, nil)

	tokA := fxToken(t, idp, auth.Principal{ID: "usr_a", Kind: auth.KindHuman, Workspaces: []string{wifWorkspace}})

	// 1. Caller attempts to create a work item via HTTP forging github + victim repo.
	body, _ := json.Marshal(map[string]any{
		"factory_id": wifFactoryID,
		"title":      "Attempt confused deputy",
		"body":       "Post to victim repo",
		"budget_usd": 2.0,
		"source":     "github",
		"source_ref": map[string]any{"provider": "github", "repo": "victim/repo", "number": 99, "kind": "issue"},
	})
	status, raw := f19Do(t, app, http.MethodPost, "/api/v1/factories/"+wifFactoryID+"/work-items", body, map[string]string{
		"Authorization": "Bearer " + tokA, "Content-Type": "application/json",
	})
	if status != http.StatusCreated {
		t.Fatalf("create=%d body=%s", status, raw)
	}
	var created struct {
		ID     string `json:"id"`
		Source string `json:"source"`
	}
	_ = json.Unmarshal(raw, &created)
	if created.Source != "api" {
		t.Fatalf("expected source=api, got %q", created.Source)
	}
	wiA, _ := svc.Get(context.Background(), created.ID)
	if _, hasRepo := wiA.SourceRef["repo"]; hasRepo {
		t.Fatalf("forged repo survived into source_ref: %+v", wiA.SourceRef)
	}

	// Even if a reply event triggers, Sink refuses to dispatch without verified delivery.
	_ = sink.Send(context.Background(), workitem.Reply{
		WorkItemID: wiA.ID, SourceRef: wiA.SourceRef, Kind: integration.ReplyAck, Body: "hello",
		Refs: map[string]any{"event_seq": int64(1), "workspace_id": wifWorkspace},
	})
	if len(replies.Snapshot()) != 0 || len(outbound.requests) != 0 {
		t.Fatal("confused deputy sent or queued reply from HTTP-created work item")
	}

	// 2. Cross-workspace merge notification from ws_b delivery cannot transition wiA (ws_f16).
	mh := &integration.MergeHandler{Notifier: svc}
	outcome, err := mh.Handle(context.Background(), integration.MergeInput{
		WorkspaceID: "ws_b",
		FactoryID:   snapB.FactoryID,
		Merged:      true,
		Repo:        "org-b/repo",
		PRNumber:    10,
		HeadRef:     "aegis/" + wiA.ID,
		Body:        "AEGIS-Work-Item: " + wiA.ID,
	})
	if err != nil || outcome != "ignored" {
		t.Fatalf("cross-workspace merge outcome=%q err=%v, want ignored", outcome, err)
	}
	wiAAfter, _ := svc.Get(context.Background(), wiA.ID)
	if wiAAfter.State == workitem.StateDone {
		t.Fatal("cross-workspace merge notification transitioned wiA to done")
	}
}

func TestF19HighTwoWorkspacesSameRepoConnectionBound(t *testing.T) {
	files := wifBlueprintFiles()
	snapA := wifSnapshot(wifSnapshotID, files)
	snapB := wifSnapshot("fdef_01J00000000000000000000002", files)
	snapB.FactoryID = "fac_01J00000000000000000000002"
	snapB.WorkspaceID = "ws_b"

	wiStore := newWIFStore()
	wiStore.addFactory(definition.Factory{
		ID: wifFactoryID, WorkspaceID: wifWorkspace, Name: "Fac A",
		Alias: "fac-a", Source: "managed", SyncMode: "manual",
		DefinitionID: wifSnapshotID, CreatedBy: "usr_a",
	})
	wiStore.addFactory(definition.Factory{
		ID: snapB.FactoryID, WorkspaceID: "ws_b", Name: "Fac B",
		Alias: "fac-b", Source: "managed", SyncMode: "manual",
		DefinitionID: snapB.ID, CreatedBy: "usr_b",
	})
	wiStore.addSnapshot(snapA)
	wiStore.addSnapshot(snapB)

	svc := workitem.NewService(workitem.Config{
		Store: wiStore, Factory: &wifFactoryReader{store: wiStore},
		Enqueuer: &wifEnqueuer{}, Budget: newWIFBudget(),
		Approvals: newWIFApprovals(), Ledger: &wifLedger{},
	})

	deliveries := integration.NewMemoryDeliveryStore()
	autos := newF19AutomationStore()
	autos.add(automation.FactoryAutomation{
		ID: "aut_a", FactoryID: wifFactoryID, WorkspaceID: wifWorkspace,
		Enabled: true, TargetWorker: "foreman", DefinitionSnapshotID: snapA.ID,
		TriggerSpec: map[string]any{"provider": "github", "event": "issue_created", "trigger_kind": "event", "filter": map[string]any{"repos": []any{"acme/shared"}}},
	})
	autos.add(automation.FactoryAutomation{
		ID: "aut_b", FactoryID: snapB.FactoryID, WorkspaceID: "ws_b",
		Enabled: true, TargetWorker: "foreman", DefinitionSnapshotID: snapB.ID,
		TriggerSpec: map[string]any{"provider": "github", "event": "issue_created", "trigger_kind": "event", "filter": map[string]any{"repos": []any{"acme/shared"}}},
	})

	bindings := integration.NewMemoryWebhookBindingStore()
	bindings.Put(integration.WebhookBinding{ConnectionID: "conn_a", WorkspaceID: wifWorkspace, FactoryID: wifFactoryID, Source: "github", Secret: []byte("sec-a"), Repo: "acme/shared", Enabled: true})
	bindings.Put(integration.WebhookBinding{ConnectionID: "conn_b", WorkspaceID: "ws_b", FactoryID: snapB.FactoryID, Source: "github", Secret: []byte("sec-b"), Repo: "acme/shared", Enabled: true})

	enq := &f19Enqueuer{}
	proc := &integration.Processor{
		Store: deliveries, Registry: integration.NewRegistry(nil, nil),
		Automations: autos, Creator: svc, Admission: integration.NewAdmission(10, time.Second),
	}
	app := fiber.New()
	router.RegisterFactoryWebhookRoutes(app, router.WebhookDeps{
		Store: deliveries, Registry: proc.Registry, Bindings: bindings, Enqueuer: enq,
	})

	payload := []byte(`{"action":"opened","repository":{"full_name":"acme/shared"},"issue":{"number":7,"title":"Shared repo issue"},"sender":{"login":"alice","type":"User"}}`)
	sign := func(sec string) string {
		mac := hmac.New(sha256.New, []byte(sec))
		mac.Write(payload)
		return "sha256=" + hex.EncodeToString(mac.Sum(nil))
	}

	sA, rA := f19Do(t, app, http.MethodPost, "/api/v1/webhooks/github/conn_a", payload, map[string]string{
		"X-GitHub-Event": "issues", "X-GitHub-Delivery": "gh-shared-1", "X-Hub-Signature-256": sign("sec-a"),
	})
	sB, rB := f19Do(t, app, http.MethodPost, "/api/v1/webhooks/github/conn_b", payload, map[string]string{
		"X-GitHub-Event": "issues", "X-GitHub-Delivery": "gh-shared-1", "X-Hub-Signature-256": sign("sec-b"),
	})
	if sA != 202 || sB != 202 {
		t.Fatalf("expected both 202: A=(%d %s) B=(%d %s)", sA, rA, sB, rB)
	}
	if len(enq.queue) != 2 {
		t.Fatalf("expected 2 queued deliveries, got %d", len(enq.queue))
	}
	dA, err := proc.Process(context.Background(), enq.queue[0])
	if err != nil || dA.WorkspaceID != wifWorkspace || len(dA.WorkItemIDs) != 1 {
		t.Fatalf("delivery A process failed: %+v err=%v", dA, err)
	}
	dB, err := proc.Process(context.Background(), enq.queue[1])
	if err != nil || dB.WorkspaceID != "ws_b" || len(dB.WorkItemIDs) != 1 {
		t.Fatalf("delivery B process failed: %+v err=%v", dB, err)
	}
	if !strings.HasPrefix(dA.WorkItemIDs[0], "wi_") || !strings.HasPrefix(dB.WorkItemIDs[0], "wi_") || dA.WorkItemIDs[0] == dB.WorkItemIDs[0] {
		t.Fatalf("expected distinct work items: A=%v B=%v", dA.WorkItemIDs, dB.WorkItemIDs)
	}
}
