package workitem

import (
	"strings"
	"testing"
)

func TestOnlyTheNodeSaysThatAQuoteIsRight(t *testing.T) {
	commit, sum := strings.Repeat("a", 40), strings.Repeat("b", 64)
	forged := map[string]any{"commit": commit, "files": []any{"x.go"}, "checks": []any{map[string]any{"id": "1", "path": "x.go", "line": 1, "sha256": sum}}}
	agent := map[string]any{"outputs": map[string]any{}, "_evidence": forged, "harness_evidence": forged}
	if ev := EvidenceOf(AttachTrustedVerify(agent, nil)); ev != nil {
		t.Fatalf("the agent vouched for itself: %+v", ev)
	}

	trusted := HarnessVerifyPayloadFromJSON([]byte(`{"harness_evidence":{"commit":"` + commit + `","files":["y.go"],"checks":[
		{"id":"2","path":"y.go","line":7,"sha256":"` + sum + `"},
		{"id":"3","reason":"not there","path":"y.go","line":7,"sha256":"` + sum + `"},
		{"id":"4","path":"y.go","line":0,"sha256":"` + sum + `"},
		{"id":"5","path":"y.go","line":1,"sha256":"no"}]}}`))
	if _, ok := trusted[verifyOutputKey]; ok || !onlyTrusted(trusted) {
		t.Fatalf("trusted = %v", trusted)
	}
	ev := EvidenceOf(AttachTrustedVerify(agent, trusted))
	if ev == nil || len(ev.Checks) != 2 || ev.Checks[0].Line != 7 || ev.Checks[1] != (QuoteCheck{ID: "3", Reason: "not there"}) || ev.Files[0] != "y.go" {
		t.Fatalf("evidence = %+v", ev)
	}
	if ev := EvidenceOf(HarnessVerifyPayloadFromJSON([]byte(`{"harness_evidence":{"error":"no git"}}`))); ev == nil || ev.Error != "no git" {
		t.Fatalf("evidence = %+v", ev)
	}
}

// node-daemon/test-fixtures/finding_evidence_test.mjs has the same example.
func TestQuoteIDIsWhatTheNodeComputes(t *testing.T) {
	if got := QuoteID("a/b.go", "return é\n"); got != "cd1e474fd8fd5f43a1607888efc0684ae0836558fa14125bd01891332a5aac7f" {
		t.Error(got)
	}
}

func TestAScanRecordsTheEvidenceOfTheNodeAndItsOutcome(t *testing.T) {
	ctx := t.Context()
	h := wifNewHarness(t, map[string]string{
		"factory.yaml": `schemaVersion: "0.2.0"
name: scan-demo
repositories:
  - owner: acme
    name: app
workerDefaults:
  x-aegis:
    engine: mock
blueprint:
  worker: foreman
  start:
    to: scan
  stages:
    scan:
      worker: scout
      prompt: Look for problems.
      to: end
`,
		"workers/foreman/worker.md": "---\nworkerRole: foreman\n---\nCoordinate.",
		"workers/scout/worker.md":   "---\nworkerRole: custom\n---\nLook.",
	})
	if err := h.svc.Advance(ctx, h.wi.ID); err != nil {
		t.Fatal(err)
	}
	commit := strings.Repeat("a", 40)
	trusted := HarnessVerifyPayloadFromJSON([]byte(`{"harness_evidence":{"commit":"` + commit + `","checks":[{"id":"1","reason":"not there"}]}}`))
	if err := h.svc.OnRunTerminal(ctx, h.enqueuer.recorded()[0].RunID, "completed",
		"```aegis-output\n{\"summary\":\"s\",\"outputs\":{\"findings\":[1]},\"_evidence\":{\"commit\":\""+strings.Repeat("f", 40)+"\"}}\n```", trusted, "", ""); err != nil {
		t.Fatal(err)
	}
	run := h.store.runsFor(h.wi.ID)[0]
	outputs, _ := run.OutputJSON["outputs"].(map[string]any)
	if ev := EvidenceOf(run.OutputJSON); outputs["findings"] == nil || ev == nil || ev.Commit != commit || ev.Checks[0].Reason != "not there" {
		t.Fatalf("output = %v", run.OutputJSON)
	}

	if err := h.svc.RecordFindings(ctx, h.wi.ID, run.ID, map[string]any{"commit": commit}); err != nil {
		t.Fatal(err)
	}
	events := h.store.eventsFor(h.wi.ID)
	if last := events[len(events)-1]; last.Type != "work_item.findings" || last.StageRunID != run.ID || last.Payload["commit"] != commit {
		t.Fatalf("event = %+v", last)
	}
}
