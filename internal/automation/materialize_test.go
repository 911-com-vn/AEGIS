package automation

import (
	"context"
	"errors"
	"testing"

	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/integration"
)

type memMaterializeStore struct {
	rows    map[string]FactoryAutomation
	order   []string
	disable int
}

func (s *memMaterializeStore) UpsertAutomation(_ context.Context, row FactoryAutomation) error {
	if s.rows == nil {
		s.rows = map[string]FactoryAutomation{}
	}
	key := row.FactoryID + "\x00" + row.Name + "\x00" + row.ID
	if _, ok := s.rows[key]; !ok {
		s.order = append(s.order, key)
	}
	s.rows[key] = row
	return nil
}

func (s *memMaterializeStore) DisableMissing(_ context.Context, factoryID string, keep []AutomationKey) (int, error) {
	want := map[string]bool{}
	for _, k := range keep {
		want[k.Name+":"+string(rune('0'+k.TriggerIndex))] = true
	}
	n := 0
	for key, row := range s.rows {
		if row.FactoryID != factoryID || !row.Enabled {
			continue
		}
		if !want[row.Name+":"+string(rune('0'+indexFromID(row.ID)))] {
			row.Enabled = false
			s.rows[key] = row
			n++
		}
	}
	s.disable = n
	return n, nil
}

func (s *memMaterializeStore) list() []FactoryAutomation {
	out := []FactoryAutomation{}
	for _, k := range s.order {
		if v, ok := s.rows[k]; ok {
			out = append(out, v)
		}
	}
	return out
}

func indexFromID(id string) int {
	for i := len(id) - 1; i >= 0; i-- {
		if id[i] >= '0' && id[i] <= '9' {
			return int(id[i] - '0')
		}
	}
	return 0
}

const f19AutomationMD = `---
displayName: Ready Issue Intake
worker: foreman
triggers:
  - provider: github
    event: issue_labeled
    filter:
      repos: [acme-eng/storefront]
      labels:
        in: [factory-ready]
  - provider: schedule
    event: cron_fired
    schedule:
      name: nightly
      cron: 0 2 * * *
---
Pick up the labeled GitHub issue and guide it through the Factory blueprint.
`

func TestMaterializeTriggersDisableAndXOR(t *testing.T) {
	store := &memMaterializeStore{}
	files := []definition.File{{Path: "automations/ready-intake/automation.md", Content: f19AutomationMD}}
	n, err := Materialize(context.Background(), store, "fac_f19", "fdef_f19", files)
	if err != nil || n != 2 {
		t.Fatalf("materialize: n=%d err=%v", n, err)
	}
	rows := store.list()
	if len(rows) != 2 {
		t.Fatalf("rows=%d", len(rows))
	}
	if rows[0].TriggerSpec["trigger_kind"] != "event" || rows[1].TriggerSpec["trigger_kind"] != "cron" {
		t.Fatalf("trigger kinds: %v / %v", rows[0].TriggerSpec, rows[1].TriggerSpec)
	}
	if rows[0].TargetWorker != "foreman" || rows[0].Prompt == "" || rows[0].DefinitionSnapshotID != "fdef_f19" {
		t.Fatalf("row 0=%+v", rows[0])
	}

	// Snapshot with only trigger 0 -> trigger 1 row disabled (not deleted).
	oneTrigger := `---
worker: foreman
triggers:
  - provider: github
    event: issue_labeled
    filter:
      repos: [acme-eng/storefront]
---
Body
`
	n, err = Materialize(context.Background(), store, "fac_f19", "fdef_f19_2",
		[]definition.File{{Path: "automations/ready-intake/automation.md", Content: oneTrigger}})
	if err != nil || n != 1 {
		t.Fatalf("second materialize: n=%d err=%v", n, err)
	}
	disabled := 0
	for _, r := range store.list() {
		if !r.Enabled {
			disabled++
		}
	}
	if disabled != 1 {
		t.Fatalf("expected 1 disabled row, got %d", disabled)
	}

	// stage XOR worker.
	bad := `---
worker: foreman
stage: implement
triggers:
  - provider: github
    event: issue_labeled
    filter:
      repos: [acme-eng/storefront]
---
Body
`
	def, err := ParseAutomationDefinition(bad)
	if err != nil {
		t.Fatal(err)
	}
	def.Name = "bad"
	if err := ValidateAutomation(def); !errors.Is(err, ErrStageWorkerXOR) {
		t.Fatalf("expected ErrStageWorkerXOR, got %v", err)
	}
}

func TestValidateFilterErrorsAndWebhook(t *testing.T) {
	if err := integration.ValidateFilter("github", "issue_labeled", integration.Filter{
		"repos":  []any{"a/b"},
		"labels": map[string]any{"in": []any{"ready"}, "not_in": []any{"ready"}},
	}); !errors.Is(err, integration.ErrConflictingMatcher) {
		t.Fatalf("expected conflicting_matcher, got %v", err)
	}
	if err := integration.ValidateFilter("github", "issue_labeled", integration.Filter{
		"repos": []any{"a/b"}, "unknown_key": []any{"x"},
	}); !errors.Is(err, integration.ErrUnknownFilterKey) {
		t.Fatalf("expected unknown_filter_key, got %v", err)
	}
	if err := ValidateWebhook("sentry", integration.CustomWebhookConfig{
		AuthMode: "signature", SignatureScheme: integration.SchemeAegisV1,
		SecretName: "SENTRY_HOOK", DeliveryIDHeader: "Authorization",
	}); !errors.Is(err, ErrInvalidWebhook) {
		t.Fatalf("credential header must be rejected, got %v", err)
	}
}
