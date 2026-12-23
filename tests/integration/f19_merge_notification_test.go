// tests/integration/f19_merge_notification_test.go — enforces R26 (D19.7, D7).
//
// Only merged=true transitions a work item to done via F16
// workitem.Service.OnMergeNotification. Unmerged close is a strict no-op, and
// no code calls any merge API. Resolution priority: pr_link artifact > branch
// aegis/wi_<id> > PR body trailer > source_ref.
package integration

import (
	"context"
	"net/http"
	"testing"

	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/factory/workitem"
)

type f19ArtifactLookup struct {
	repo   string
	number int
	wiID   string
}

func (a *f19ArtifactLookup) FindPRLink(_ context.Context, repo string, number int) (string, bool, error) {
	if a.repo == repo && a.number == number && a.wiID != "" {
		return a.wiID, true, nil
	}
	return "", false, nil
}

func f19SeedWorkItem(t *testing.T, h *f19Harness, title string) workitem.WorkItem {
	t.Helper()
	payload := []byte(`{"action":"opened","repository":{"full_name":"acme/demo"},"pull_request":{"number":77}}`)
	dlv, _, derr := h.deliveries.InsertIdempotent(context.Background(), integration.Delivery{
		ID:            "dlv_seed_" + title,
		Source:        "github",
		DeliveryID:    "gh-seed-" + title,
		WorkspaceID:   wifWorkspace,
		FactoryID:     wifFactoryID,
		SignatureOK:   true,
		PayloadSHA256: integration.PayloadSHA256(payload),
		Payload:       payload,
		ProcessStatus: integration.StatusDone,
	})
	if derr != nil {
		t.Fatalf("seed delivery: %v", derr)
	}
	wi, replay, err := h.wiSvc.Create(context.Background(), workitem.CreateInput{
		FactoryID: wifFactoryID, WorkspaceID: wifWorkspace,
		DefinitionSnapshotID: wifSnapshotID,
		Title: title, Body: "F19 merge notification fixture",
		Source: "github",
		SourceRef: map[string]any{
			"provider": "github", "repo": "acme/demo", "number": 77, "kind": "pr",
			"delivery_id": dlv.ID,
		},
		IdempotencyKey: "f19-seed-" + title,
		BudgetUSD:      2.5, CreatedBy: "usr_alice", ActorType: "human",
		VerifiedDelivery: true,
	})
	if err != nil || replay {
		t.Fatalf("seed work item: replay=%v err=%v", replay, err)
	}
	return wi
}

func TestF19MergeNotificationOnlyWhenMerged(t *testing.T) {
	h := f19NewHarness(t)
	wi := f19SeedWorkItem(t, h, "Merge target")

	// Unmerged close -> ignored, state unchanged.
	unmerged := []byte(`{"action":"closed","repository":{"full_name":"acme/demo"},
		"pull_request":{"number":77,"merged":false,"head":{"ref":"aegis/` + wi.ID + `"}}}`)
	status, raw := f19Do(t, h.app, http.MethodPost, "/api/v1/webhooks/github",
		unmerged, f19GithubHeaders(unmerged, "dlv-unmerged-1"))
	if status != 202 {
		t.Fatalf("unmerged ingress: status=%d body=%s", status, raw)
	}
	_ = f19ProcessEnqueued(t, h)
	got, err := h.wiSvc.Get(context.Background(), wi.ID)
	if err != nil || got.State == workitem.StateDone {
		t.Fatalf("unmerged close changed state: state=%s err=%v", got.State, err)
	}

	// Merged=true -> canonical pull_request_merged -> OnMergeNotification -> done.
	merged := []byte(`{"action":"closed","repository":{"full_name":"acme/demo"},
		"pull_request":{"number":77,"merged":true,"html_url":"https://github.com/acme/demo/pull/77",
		"head":{"ref":"aegis/` + wi.ID + `"}},"merge_commit_sha":"deadbeef"}`)
	headers := f19GithubHeaders(merged, "dlv-merged-1")
	status, raw = f19Do(t, h.app, http.MethodPost, "/api/v1/webhooks/github", merged, headers)
	if status != 202 {
		t.Fatalf("merged ingress: status=%d body=%s", status, raw)
	}
	processed := f19ProcessEnqueued(t, h)
	last := processed[len(processed)-1]
	if last.ProcessStatus != integration.StatusDone {
		t.Fatalf("merged delivery status=%s error=%s", last.ProcessStatus, last.Error)
	}
	got, err = h.wiSvc.Get(context.Background(), wi.ID)
	if err != nil || got.State != workitem.StateDone {
		t.Fatalf("merged work item must be done: state=%s err=%v", got.State, err)
	}
	if got.Result["merge_commit_sha"] != "deadbeef" || got.Result["pr_url"] == nil {
		t.Fatalf("merge result missing: %+v", got.Result)
	}
	events, _, err := h.wiSvc.Events(context.Background(), wi.ID, 0, 100, "")
	if err != nil || !f19HasEventType(events, "work_item.completed", "merge_notified") {
		t.Fatalf("expected work_item.completed{reason:merge_notified}, events=%+v err=%v", events, err)
	}
}

func f19HasEventType(events []workitem.Event, typ, reason string) bool {
	for _, ev := range events {
		if ev.Type == typ {
			if reason == "" || ev.Payload["reason"] == reason {
				return true
			}
		}
	}
	return false
}

func TestF19MergeResolutionPriorityOrder(t *testing.T) {
	h := f19NewHarness(t)
	wi := f19SeedWorkItem(t, h, "Priority target")
	handler := &integration.MergeHandler{
		Artifacts: &f19ArtifactLookup{repo: "acme/demo", number: 77, wiID: "wi_FROM_ARTIFACT"},
		WorkItems: &f19WorkItemLookup{svc: h.wiSvc},
		Notifier:  &f19RecordingMerge{},
	}
	notifier := handler.Notifier.(*f19RecordingMerge)

	// 1. pr_link artifact wins over branch/trailer/source_ref.
	outcome, err := handler.Handle(context.Background(), integration.MergeInput{
		Merged: true, Repo: "acme/demo", PRNumber: 77,
		HeadRef: "aegis/" + wi.ID, Body: "AEGIS-Work-Item: " + wi.ID,
	})
	if err != nil || outcome != "done" || notifier.calls[0].WorkItemID != "wi_FROM_ARTIFACT" {
		t.Fatalf("priority 1: outcome=%s err=%v calls=%+v", outcome, err, notifier.calls)
	}
	// 2. Branch beats trailer and source_ref.
	handler.Artifacts = nil
	_, _ = handler.Handle(context.Background(), integration.MergeInput{
		Merged: true, Repo: "acme/demo", PRNumber: 77,
		HeadRef: "aegis/" + wi.ID, Body: "AEGIS-Work-Item: wi_FROM_TRAILER",
	})
	if notifier.calls[1].WorkItemID != wi.ID {
		t.Fatalf("priority 2: got %s want %s", notifier.calls[1].WorkItemID, wi.ID)
	}
	// 3. Trailer beats source_ref.
	_, _ = handler.Handle(context.Background(), integration.MergeInput{
		Merged: true, Repo: "acme/demo", PRNumber: 77,
		Body: "AEGIS-Work-Item: wi_FROM_TRAILER",
	})
	if notifier.calls[2].WorkItemID != "wi_FROM_TRAILER" {
		t.Fatalf("priority 3: got %s", notifier.calls[2].WorkItemID)
	}
	// 4. source_ref fallback.
	_, _ = handler.Handle(context.Background(), integration.MergeInput{
		Merged: true, Repo: "acme/demo", PRNumber: 77,
	})
	if notifier.calls[3].WorkItemID != wi.ID {
		t.Fatalf("priority 4: got %s", notifier.calls[3].WorkItemID)
	}
	// Unmerged never calls the notifier.
	before := len(notifier.calls)
	outcome, err = handler.Handle(context.Background(), integration.MergeInput{
		Merged: false, Repo: "acme/demo", PRNumber: 77, HeadRef: "aegis/" + wi.ID,
	})
	if err != nil || outcome != "ignored" || len(notifier.calls) != before {
		t.Fatalf("unmerged must be no-op: outcome=%s err=%v calls=%d", outcome, err, len(notifier.calls))
	}
}
