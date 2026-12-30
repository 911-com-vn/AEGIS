package integration

import (
	"strings"
	"testing"
)

func TestBuildLastDeliveryQuery_NoOptionalPredicates(t *testing.T) {
	cases := []struct {
		name        string
		factoryID   string
		source      string
		includeTest bool
		wantArgs    int
		wantAll     []string
		forbid      []string
	}{
		{
			name:        "unfiltered excluding test",
			includeTest: false,
			wantArgs:    0,
			wantAll:     []string{"source <> 'manual'", "is_test = FALSE"},
			forbid:      []string{"= '' OR", "factory_id =", "source = $"},
		},
		{
			name:        "factory and source including test",
			factoryID:   "fac-1",
			source:      "github",
			includeTest: true,
			wantArgs:    2,
			wantAll:     []string{"factory_id = $1", "source = $2"},
			forbid:      []string{"= '' OR", "is_test = FALSE"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q, args := buildLastDeliveryQuery(tc.factoryID, tc.source, tc.includeTest)
			if len(args) != tc.wantArgs {
				t.Fatalf("len(args) = %d, want %d (q=%s)", len(args), tc.wantArgs, q)
			}
			for _, w := range tc.wantAll {
				if !strings.Contains(q, w) {
					t.Errorf("query missing %q: %s", w, q)
				}
			}
			for _, f := range tc.forbid {
				if strings.Contains(q, f) {
					t.Errorf("query should not contain %q: %s", f, q)
				}
			}
		})
	}
}

func BenchmarkBuildLastDeliveryQuery(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		q, args := buildLastDeliveryQuery("fac-1", "github", false)
		if len(q) == 0 || len(args) == 0 {
			b.Fatal("empty")
		}
	}
}
