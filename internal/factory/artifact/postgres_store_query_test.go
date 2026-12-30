package artifact

import (
	"strings"
	"testing"
)

func TestBuildArtifactListQuery_NoOptionalPredicates(t *testing.T) {
	cases := []struct {
		name      string
		f         ListFilter
		wantArgs  int
		wantSub   bool
		wantWhere []string
	}{
		{
			name:     "empty filter omits optional clauses and cursor subquery",
			f:        ListFilter{},
			wantArgs: 1,
			wantSub:  false,
		},
		{
			name:      "factory and kind only",
			f:         ListFilter{FactoryID: "fac-1", Kind: "pr_link"},
			wantArgs:  3,
			wantSub:   false,
			wantWhere: []string{"factory_id=$1", "kind=$2", "LIMIT $3"},
		},
		{
			name:      "all filters with cursor",
			f:         ListFilter{FactoryID: "fac-1", WorkItemID: "wi-1", Kind: "diff", Cursor: "art-9"},
			wantArgs:  5,
			wantSub:   true,
			wantWhere: []string{"factory_id=$1", "work_item_id=$2", "kind=$3", "WHERE id=$4", "LIMIT $5"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q, args := buildArtifactListQuery(tc.f, 50)
			if len(args) != tc.wantArgs {
				t.Fatalf("len(args) = %d, want %d (q=%s)", len(args), tc.wantArgs, q)
			}
			if strings.Contains(q, "= '' OR") {
				t.Fatalf("query still contains generic-plan optional predicate: %s", q)
			}
			hasSub := strings.Contains(q, "SELECT created_at, id FROM artifacts WHERE id=")
			if hasSub != tc.wantSub {
				t.Fatalf("hasCursorSubquery = %v, want %v (q=%s)", hasSub, tc.wantSub, q)
			}
			for _, w := range tc.wantWhere {
				if !strings.Contains(q, w) {
					t.Errorf("query missing %q: %s", w, q)
				}
			}
		})
	}
}

func BenchmarkBuildArtifactListQuery(b *testing.B) {
	f := ListFilter{FactoryID: "fac-1", WorkItemID: "wi-1", Kind: "pr_link"}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		q, args := buildArtifactListQuery(f, 50)
		if len(q) == 0 || len(args) == 0 {
			b.Fatal("empty")
		}
	}
}
