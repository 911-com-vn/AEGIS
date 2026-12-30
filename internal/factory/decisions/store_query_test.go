package decisions

import (
	"strings"
	"testing"
)

func TestBuildDecisionListQuery(t *testing.T) {
	tests := []struct {
		name     string
		filter   Filter
		wantSub  []string
		forbid   []string
		wantArgs int
	}{
		{
			name:     "unfiltered omits optional predicates and unnest",
			filter:   Filter{},
			wantSub:  []string{"workspace_id = $1", "ORDER BY first DESC LIMIT $2"},
			forbid:   []string{"factory_id =", "work_item_id =", "made_by_kind =", "COALESCE(about, id) <", "unnest(", " = '' OR "},
			wantArgs: 1,
		},
		{
			name:     "factory only uses explicit predicate",
			filter:   Filter{FactoryID: "fac_1", Limit: 25},
			wantSub:  []string{"workspace_id = $1", "AND factory_id = $2", "ORDER BY first DESC LIMIT $3"},
			forbid:   []string{"work_item_id =", "made_by_kind =", "COALESCE(about, id) <", "unnest(", " = '' OR "},
			wantArgs: 2,
		},
		{
			name: "all filters and text search",
			filter: Filter{
				FactoryID:  "fac_1",
				WorkItemID: "wi_1",
				MadeByKind: Human,
				Before:     42,
				Text:       "round total",
				Limit:      10,
			},
			wantSub: []string{
				"workspace_id = $1",
				"AND factory_id = $2",
				"AND work_item_id = $3",
				"AND made_by_kind = $4",
				"AND COALESCE(about, id) < $5",
				"unnest($6::text[])",
				"ORDER BY first DESC LIMIT $7",
			},
			forbid:   []string{" = '' OR ", " = 0 OR "},
			wantArgs: 6,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			q, args := buildDecisionListQuery(tc.filter)
			if len(args) != tc.wantArgs {
				t.Fatalf("got %d args (%v), want %d", len(args), args, tc.wantArgs)
			}
			for _, sub := range tc.wantSub {
				if !strings.Contains(q, sub) {
					t.Errorf("query %q missing %q", q, sub)
				}
			}
			for _, bad := range tc.forbid {
				if strings.Contains(q, bad) {
					t.Errorf("query %q unexpectedly contains %q", q, bad)
				}
			}
		})
	}
}

func BenchmarkBuildDecisionListQuery(b *testing.B) {
	f := Filter{FactoryID: "fac_1", Before: 100, Limit: 50}
	for i := 0; i < b.N; i++ {
		q, args := buildDecisionListQuery(f)
		if q == "" || len(args) == 0 {
			b.Fatal("empty")
		}
	}
}
