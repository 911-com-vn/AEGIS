// tests/integration/f19_webhook_github_intake_test.go — F19 GitHub intake
// contract (R26/D19.1/D19.11): raw-body HMAC, canonical event kind, production
// (non-test) delivery attribution, and replay idempotency.
package integration

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/factory/integration"
)

func TestF19GitHubIntakeCanonicalEventAndIdempotency(t *testing.T) {
	h := f19NewHarness(t)
	f19WireAutomation(h, "aut_f19_intake", "github", "issue_labeled", map[string]any{
		"repos":  []any{"acme/demo"},
		"labels": map[string]any{"in": []any{"factory-ready"}},
	})

	body := []byte(`{"action":"labeled","repository":{"full_name":"acme/demo"},
		"label":{"name":"factory-ready"},
		"issue":{"number":99,"title":"Intake contract","labels":[{"name":"factory-ready"}]},
		"sender":{"login":"alice","type":"User"}}`)
	headers := f19GithubHeaders(body, "dlv-gh-intake-1")
	status, raw := f19Do(t, h.app, http.MethodPost, "/api/v1/webhooks/github", body, headers)
	if status != http.StatusAccepted {
		t.Fatalf("ingress: status=%d body=%s", status, raw)
	}
	row, err := h.deliveries.GetByExternalID(context.Background(), "github", "dlv-gh-intake-1")
	if err != nil {
		t.Fatal(err)
	}
	if !row.SignatureOK || row.EventKind != "github.issues" || row.Action != "issues" {
		t.Fatalf("ingress record mismatch: %+v", row)
	}
	if row.IsTest || row.SkipReason != "" {
		t.Fatalf("production intake must not be test/skipped: is_test=%v skip_reason=%q", row.IsTest, row.SkipReason)
	}
	processed := f19ProcessEnqueued(t, h)
	if len(processed) != 1 || processed[0].ProcessStatus != integration.StatusDone {
		t.Fatalf("processed=%+v", processed)
	}
	// Fan-out normalizes the raw GitHub event to its canonical kind/action.
	if processed[0].EventKind != "github.issue_labeled" || processed[0].Action != "labeled" {
		t.Fatalf("canonical event mismatch: %+v", processed[0])
	}
	if len(processed[0].WorkItemIDs) != 1 || processed[0].WorkItemIDs[0] == "" {
		t.Fatalf("intake did not create a work item: %+v", processed[0])
	}
	if got := len(h.wiStore.SnapshotF19()); got != 1 {
		t.Fatalf("work item count=%d, want 1", got)
	}

	// Replay of the same X-GitHub-Delivery is a strict no-op.
	before := len(h.enq.queue)
	status, raw = f19Do(t, h.app, http.MethodPost, "/api/v1/webhooks/github", body, headers)
	if status != http.StatusOK || !strings.Contains(string(raw), `"duplicate"`) {
		t.Fatalf("replay ingress: status=%d body=%s", status, raw)
	}
	if len(h.enq.queue) != before {
		t.Fatalf("replay enqueued %d new deliveries", len(h.enq.queue)-before)
	}
	if got := len(h.wiStore.SnapshotF19()); got != 1 {
		t.Fatalf("replay created work items: count=%d", got)
	}
}
