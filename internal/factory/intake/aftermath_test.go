package intake

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/factory/integration/github"
	"github.com/aegis/aegis/internal/factory/publish"
)

type merges struct {
	row     publish.Row
	outcome string
}

func (m *merges) Merged(context.Context) ([]publish.Row, error) {
	if m.outcome != "" {
		return nil, nil
	}
	return []publish.Row{m.row}, nil
}
func (m *merges) SetAftermath(_ context.Context, _, outcome string) (bool, error) {
	m.outcome = outcome
	return true, nil
}

func TestAftermath(t *testing.T) {
	merge, parent := strings.Repeat("b", 40), strings.Repeat("a", 40)
	checks := func(conclusion string) map[string]any {
		return map[string]any{"check_runs": []any{map[string]any{"id": 1, "name": "x", "status": "completed", "conclusion": conclusion}}}
	}
	commit := func(msg string) []any {
		return []any{map[string]any{"sha": "c", "commit": map[string]any{"message": msg}}}
	}
	for name, tc := range map[string]struct {
		age     time.Duration
		commits []any
		after   any
		before  any
		moved   bool
		want    string
		why     string
	}{
		"early":              {time.Hour, nil, checks("success"), nil, false, "", ""},
		"clean":              {25 * time.Hour, commit("feat: other"), checks("success"), nil, false, Clean, ""},
		"no word from CI":    {25 * time.Hour, nil, map[string]any{"check_runs": []any{}}, nil, false, NoData, ""},
		"git revert":         {time.Hour, commit("Revert \"x\"\n\nThis reverts commit " + merge + "."), checks("success"), nil, false, Reverted, "This reverts"},
		"revert button":      {time.Hour, commit("Revert \"x (#7)\" (#9)\n\nReverts acme/demo#7"), checks("success"), nil, false, Reverted, "Reverts"},
		"another revert":     {time.Hour, commit("Revert \"y (#77)\""), checks("success"), nil, false, "", ""},
		"broke main":         {time.Hour, nil, checks("failure"), checks("success"), false, BrokeMain, "pull/8"},
		"broke main, passed": {time.Hour, nil, checks("failure"), checks("success"), true, BrokeMain, "moved on"},
		"was broken before":  {time.Hour, nil, checks("failure"), checks("failure"), false, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			head := merge
			if tc.moved {
				head = parent
			}
			a := api{
				"/commits": tc.commits, "/commits/" + merge + "/check-runs": tc.after, "/commits/" + parent + "/check-runs": tc.before,
				"/check-runs/1/annotations": []any{}, "/git/commits/" + merge: map[string]any{"parents": []any{map[string]any{"sha": parent}}},
				"/git/ref/heads/main": map[string]any{"object": map[string]any{"sha": head}}, "/git/commits/" + parent: map[string]any{"tree": map[string]any{"sha": "t"}},
				"/git/commits": map[string]any{"sha": "r"}, "/git/refs": map[string]any{}, "/pulls": map[string]any{"number": 8, "html_url": "https://github.com/acme/demo/pull/8"},
			}
			end := time.Now().Add(-tc.age)
			st := &merges{row: publish.Row{Repo: "acme/demo", Base: "main", PRNumber: 7, MergeSHA: merge, EndedAt: &end}}
			why := ""
			w := &Aftermath{Store: st, GitHub: &github.Client{BaseURL: "https://api.github.com", Token: "t", Transport: a},
				OnEnd: func(_ context.Context, _ publish.Row, _, s string) { why = s }}
			if err := w.Tick(t.Context()); err != nil {
				t.Fatal(err)
			}
			if st.outcome != tc.want || !strings.Contains(why, tc.why) {
				t.Errorf("outcome = %q (%q), want %q (%q)", st.outcome, why, tc.want, tc.why)
			}
		})
	}
}
