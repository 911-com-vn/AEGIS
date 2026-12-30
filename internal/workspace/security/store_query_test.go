package security

import (
	"strings"
	"testing"
)

func TestBuildListFindingsQuery(t *testing.T) {
	tests := []struct {
		name     string
		scanID   string
		status   string
		wantSub  []string
		forbid   []string
		wantArgs int
	}{
		{
			name:     "workspace only",
			wantSub:  []string{"WHERE workspace_id=$1", "ORDER BY CASE severity"},
			forbid:   []string{"scan_id=", "status=", "::text='' OR"},
			wantArgs: 1,
		},
		{
			name:     "scan only",
			scanID:   "scan_1",
			wantSub:  []string{"WHERE workspace_id=$1", "AND scan_id=$2"},
			forbid:   []string{"status=", "::text='' OR"},
			wantArgs: 2,
		},
		{
			name:     "status only",
			status:   "open",
			wantSub:  []string{"WHERE workspace_id=$1", "AND status=$2"},
			forbid:   []string{"scan_id=", "::text='' OR"},
			wantArgs: 2,
		},
		{
			name:     "both filters",
			scanID:   "scan_1",
			status:   "open",
			wantSub:  []string{"WHERE workspace_id=$1", "AND scan_id=$2", "AND status=$3"},
			forbid:   []string{"::text='' OR"},
			wantArgs: 3,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			q, args := buildListFindingsQuery("ws_1", tc.scanID, tc.status)
			if len(args) != tc.wantArgs {
				t.Fatalf("got %d args, want %d", len(args), tc.wantArgs)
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

func BenchmarkBuildListFindingsQuery(b *testing.B) {
	for i := 0; i < b.N; i++ {
		q, args := buildListFindingsQuery("ws_1", "scan_1", "open")
		if q == "" || len(args) == 0 {
			b.Fatal("empty")
		}
	}
}
