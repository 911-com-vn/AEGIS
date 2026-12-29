package main

import (
	"testing"

	"github.com/aegis/aegis/internal/factory/workitem"
)

func TestIsFindingScanWorkItem(t *testing.T) {
	cases := []struct {
		name string
		wi   workitem.WorkItem
		want bool
	}{
		{
			name: "scheduled cron scan",
			wi:   workitem.WorkItem{Source: "cron"},
			want: true,
		},
		{
			name: "manually fired scan automation from console",
			wi: workitem.WorkItem{
				Source: "automation",
				SourceRef: map[string]any{
					"automation_id":   "aut_fac_1_scan-security_0",
					"automation_name": "scan-security",
					"provider":        "schedule",
				},
			},
			want: true,
		},
		{
			name: "work item spawned from accepted proposal must not recurse",
			wi: workitem.WorkItem{
				Source: "automation",
				SourceRef: map[string]any{
					"origin":   "scan:deadbeef",
					"proposal": "prp_123",
				},
			},
			want: false,
		},
		{
			name: "automation with both proposal and automation_id must not recurse",
			wi: workitem.WorkItem{
				Source: "automation",
				SourceRef: map[string]any{
					"automation_id": "aut_1",
					"proposal":      "prp_123",
				},
			},
			want: false,
		},
		{
			name: "automation without automation_id",
			wi:   workitem.WorkItem{Source: "automation", SourceRef: map[string]any{}},
			want: false,
		},
		{
			name: "regular api work item",
			wi:   workitem.WorkItem{Source: "api"},
			want: false,
		},
		{
			name: "github issue work item",
			wi:   workitem.WorkItem{Source: "github"},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isFindingScanWorkItem(tc.wi); got != tc.want {
				t.Fatalf("isFindingScanWorkItem(%+v) = %v, want %v", tc.wi, got, tc.want)
			}
		})
	}
}
