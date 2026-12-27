// tests/integration/f19_webhook_idempotency_test.go — enforces R26 (D19.3).
//
// Replaying the same (source, delivery_id) returns status:duplicate and creates
// zero additional work items. Provider adapters outside v1 return an explicit
// not_implemented error (D19.5).
package integration

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/factory/integration"
)

func TestF19WebhookReplayIsIdempotent(t *testing.T) {
	h := f19NewHarness(t)
	f19WireAutomation(h, "aut_f19_01", "github", "issue_created", map[string]any{
		"repos": []any{"acme/demo"},
	})
	body := []byte(`{"action":"opened","repository":{"full_name":"acme/demo"},"issue":{"number":11,"title":"Idempotency check"}}`)
	headers := f19GithubHeaders(body, "dlv-replay-1")

	status, raw := f19Do(t, h.app, http.MethodPost, "/api/v1/webhooks/github", body, headers)
	if status != 202 {
		t.Fatalf("first delivery: status=%d body=%s", status, raw)
	}
	processed := f19ProcessEnqueued(t, h)
	if len(processed) != 1 || len(processed[0].WorkItemIDs) != 1 {
		t.Fatalf("first process: %+v", processed)
	}
	firstWI := processed[0].WorkItemIDs[0]
	countBefore := len(h.wiStore.SnapshotF19())

	// Exact replay of the same delivery + provider retry.
	for i := 0; i < 3; i++ {
		status, raw = f19Do(t, h.app, http.MethodPost, "/api/v1/webhooks/github", body, headers)
		if status != 200 || !strings.Contains(string(raw), `"status":"duplicate"`) {
			t.Fatalf("replay %d: status=%d body=%s", i, status, raw)
		}
	}
	if len(h.enq.queue) != 1 {
		t.Fatalf("replay enqueued extra work: %d", len(h.enq.queue))
	}
	if got := len(h.wiStore.SnapshotF19()); got != countBefore {
		t.Fatalf("replay added work items: before=%d after=%d", countBefore, got)
	}
	if ids := h.deliveries.Snapshot(); len(ids) != 1 || ids[0].WorkItemID != firstWI {
		t.Fatalf("deliveries ledger changed on replay: %+v", ids)
	}
}

func TestF19AdapterRegistryNotImplemented(t *testing.T) {
	h := f19NewHarness(t)
	// Wave 4 (#47) implemented GitLab, Teams, Jira, and Azure DevOps adapters.
	for _, p := range []string{"gitlab", "teams", "jira", "azure_devops"} {
		if _, err := h.registry.Get(p); err != nil {
			t.Fatalf("provider %s: expected registered adapter, got %v", p, err)
		}
	}
	// Unknown providers must fail explicitly with ErrUnknownSource / 404.
	for _, p := range []string{"bitbucket", "pagerduty"} {
		if _, err := h.registry.Get(p); !errors.Is(err, integration.ErrUnknownSource) {
			t.Fatalf("provider %s: expected unknown_source, got %v", p, err)
		}
		status, raw := f19Do(t, h.app, http.MethodPost, "/api/v1/webhooks/"+p, []byte(`{}`), nil)
		if status != http.StatusNotFound || !strings.Contains(string(raw), "unknown_source") {
			t.Fatalf("provider %s route: status=%d body=%s", p, status, raw)
		}
	}
}

// SnapshotF19 counts work items on the shared F16 in-memory store without
// touching lane files.
func (s *wifStore) SnapshotF19() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.items))
	for id := range s.items {
		out = append(out, id)
	}
	return out
}

var _ = context.Background
