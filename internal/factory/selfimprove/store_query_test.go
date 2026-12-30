package selfimprove

import (
	"strings"
	"testing"
)

func TestBuildProposalListQuery_NoOptionalPredicates(t *testing.T) {
	cases := []struct {
		name     string
		fac      string
		status   string
		worker   string
		cursor   string
		wantArgs int
		wantSub  bool
		wantAll  []string
	}{
		{
			name:     "unfiltered omits WHERE and cursor subquery",
			wantArgs: 1,
			wantSub:  false,
			wantAll:  []string{"ORDER BY created_at DESC, id ASC LIMIT $1"},
		},
		{
			name:     "factory and status",
			fac:      "fac-1",
			status:   "proposed",
			wantArgs: 3,
			wantSub:  false,
			wantAll:  []string{"WHERE factory_id=$1 AND status=$2", "LIMIT $3"},
		},
		{
			name:     "all filters with cursor",
			fac:      "fac-1",
			status:   "proposed",
			worker:   "coder",
			cursor:   "prop-42",
			wantArgs: 5,
			wantSub:  true,
			wantAll:  []string{"WHERE factory_id=$1 AND status=$2 AND worker_slug=$3", "id=$4", "LIMIT $5"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q, args := buildProposalListQuery(tc.fac, tc.status, tc.worker, tc.cursor, 50)
			if len(args) != tc.wantArgs {
				t.Fatalf("len(args) = %d, want %d (q=%s)", len(args), tc.wantArgs, q)
			}
			if strings.Contains(q, "= '' OR") {
				t.Fatalf("query still contains generic-plan optional predicate: %s", q)
			}
			if tc.fac == "" && tc.status == "" && tc.worker == "" && tc.cursor == "" && strings.Contains(q, " WHERE ") {
				t.Fatalf("unfiltered query should not have WHERE: %s", q)
			}
			hasSub := strings.Contains(q, "SELECT created_at FROM improvement_proposals WHERE id=")
			if hasSub != tc.wantSub {
				t.Fatalf("hasCursorSubquery = %v, want %v (q=%s)", hasSub, tc.wantSub, q)
			}
			for _, w := range tc.wantAll {
				if !strings.Contains(q, w) {
					t.Errorf("query missing %q: %s", w, q)
				}
			}
		})
	}
}

func BenchmarkBuildProposalListQuery(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		q, args := buildProposalListQuery("fac-1", "proposed", "coder", "", 50)
		if len(q) == 0 || len(args) == 0 {
			b.Fatal("empty")
		}
	}
}
