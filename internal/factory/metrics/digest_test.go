package metrics

import (
	"strings"
	"testing"
	"time"
)

func TestFormatMorningDigestMarkdownOrderCapAndNotLogged(t *testing.T) {
	pass := true
	md := FormatMorningDigestMarkdown(MorningDigest{
		FactoryID:   "fac_0123456789ABCDEFGHJKMNPQRS",
		FactoryName: "Night Factory",
		Paused:      false,
		WindowHours: 12,
		GeneratedAt: time.Date(2026, 12, 27, 7, 0, 0, 0, time.UTC),
		Decisions: []DigestDecisionItem{
			{WorkItemID: "wi_park1", Title: "Retry policy", State: "awaiting_human", Detail: "Should 429 backoff cap at 60s?"},
		},
		PRs: []DigestPRItem{
			{WorkItemID: "wi_small", Title: "Fix typo", PRURL: "https://github.com/acme/app/pull/1", DiffAdded: 5, DiffDeleted: 2, VerifyPassed: &pass},
			{WorkItemID: "wi_big", Title: "Migrate billing", PRURL: "https://github.com/acme/app/pull/2", DiffAdded: 400, DiffDeleted: 800, VerifyPassed: &pass},
		},
		Totals: DigestTotals{WorkItems: 3, Done: 2, PRsReady: 2, Parked: 1},
	})

	lines := strings.Split(md, "\n")
	if len(lines) > 25 {
		t.Fatalf("digest exceeded 25 lines (%d):\n%s", len(lines), md)
	}
	if strings.Index(md, "## 1) Decisions needed") > strings.Index(md, "## 2) PRs ready") {
		t.Fatalf("decisions must appear before PRs:\n%s", md)
	}
	if strings.Index(md, "wi_big") > strings.Index(md, "wi_small") {
		t.Fatalf("largest diff PR must appear before small PR:\n%s", md)
	}
	if !strings.Contains(md, "cost=not logged") || !strings.Contains(md, "compute=not logged") {
		t.Fatalf("nil metrics must render as 'not logged':\n%s", md)
	}
}
