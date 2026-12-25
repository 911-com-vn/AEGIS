package blueprint

import (
	"fmt"
	"testing"
)

func TestRouteByData(t *testing.T) {
	yes := Edge{Target: "review", When: "Tests passed.", If: &Condition{Output: "ok", Equals: true}}
	low := Edge{Target: "rework", When: "Low score.", Index: 1, If: conditionOf(map[string]any{"if": map[string]any{"output": "score", "lte": 3}})}
	prose := Edge{Target: "plan", When: "Anything else.", Index: 2}
	edges := []Edge{yes, low, prose}

	for name, tc := range map[string]struct {
		outputs map[string]any
		chosen  string
		open    []string
	}{
		"first holds":                    {map[string]any{"ok": true, "score": 1.0}, "review", nil},
		"second holds":                   {map[string]any{"ok": false, "score": 3.0}, "rework", nil},
		"all data edges ruled out":       {map[string]any{"ok": false, "score": 4.0}, "", []string{"plan"}},
		"missing output":                 {map[string]any{}, "", []string{"review", "rework", "plan"}},
		"wrong type":                     {map[string]any{"ok": "true", "score": 9.0}, "", []string{"review", "plan"}},
		"a later match waits on unknown": {map[string]any{"score": 1.0}, "", []string{"review", "rework", "plan"}},
	} {
		chosen, open := RouteByData(edges, tc.outputs)
		got := ""
		if chosen != nil {
			got = chosen.Target
		}
		var targets []string
		for _, e := range open {
			targets = append(targets, e.Target)
		}
		if got != tc.chosen || fmt.Sprint(targets) != fmt.Sprint(tc.open) {
			t.Errorf("%s: chosen=%q open=%v, want %q %v", name, got, targets, tc.chosen, tc.open)
		}
	}
}
