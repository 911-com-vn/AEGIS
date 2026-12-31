package metrics

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// An alert on a metric nobody exports never fires.
func TestAlertsUseExportedMetrics(t *testing.T) {
	data, err := os.ReadFile("../../deploy/prometheus/alerts.yaml")
	if err != nil {
		t.Fatal(err)
	}
	r := NewRegistry()
	r.ObserveLaneDuration("fast", 0)
	r.BudgetConsumed.WithLabelValues("ws", "")
	r.EngineQuotaErrors.WithLabelValues("claude")
	r.OrphanContainersReaped.WithLabelValues("node_default")
	known := map[string]bool{}
	families, err := r.Reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range families {
		known[f.GetName()] = true
	}
	rules := string(data)
	for _, m := range regexp.MustCompile(`record: (\w+)`).FindAllStringSubmatch(rules, -1) {
		known[m[1]] = true
	}
	for _, name := range regexp.MustCompile(`aegis_\w+`).FindAllString(rules, -1) {
		if !known[strings.TrimSuffix(name, "_bucket")] {
			t.Errorf("alerts.yaml uses %s, which nothing exports", name)
		}
	}
}

func TestAddPromptTokensIgnoresImpossibleReports(t *testing.T) {
	r := NewRegistry()
	r.AddPromptTokens(-1, 5, 5)
	r.AddPromptTokens(1e300, 5, 5)
	r.AddPromptTokens(10, 80, 10)
	families, _ := r.Reg.Gather()
	total := 0.0
	for _, f := range families {
		if f.GetName() == "aegis_prompt_tokens_total" {
			for _, m := range f.GetMetric() {
				total += m.GetCounter().GetValue()
			}
		}
	}
	if total != 100 {
		t.Errorf("total %v want 100", total)
	}
}
