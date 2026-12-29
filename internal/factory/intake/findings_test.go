package intake

import (
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/factory/workitem"
)

func TestOnlyAFindingWithEvidenceBecomesWork(t *testing.T) {
	const quote = "\treturn 5 // wrong"
	sum := strings.Repeat("c", 64)
	quoted := func(path, q string) map[string]any { return map[string]any{"path": path, "line": "12", "quote": q} }
	finding := func(files []any, evidence ...any) map[string]any {
		return map[string]any{"title": "Total is wrong", "body": "It says 5.", "files": files, "stage": "fix", "evidence": evidence}
	}
	checked := map[string]any{"commit": head, "files": []any{"a.go", "b.go"}, "checks": []any{
		map[string]any{"id": workitem.QuoteID("a.go", quote), "path": "a.go", "line": 7, "sha256": sum},
		map[string]any{"id": workitem.QuoteID("a.go", "invented"), "reason": "the quote is not in the file at this commit"},
	}}
	good := finding([]any{"a.go"}, quoted("a.go", quote))
	for name, tc := range map[string]struct {
		finding any
		checked any
		dropped string
	}{
		"right":                       {good, checked, ""},
		"right, and one that is not":  {finding([]any{"a.go", "b.go"}, quoted("a.go", "invented"), quoted("a.go", quote)), checked, ""},
		"invented":                    {finding([]any{"a.go"}, quoted("a.go", "invented")), checked, "a.go: the quote is not in the file"},
		"not checked":                 {finding([]any{"a.go"}, quoted("a.go", "something else")), checked, "did not check this quote"},
		"right quote, other file":     {finding([]any{"a.go"}, quoted("b.go", quote)), checked, "did not check this quote"},
		"no evidence":                 {finding([]any{"a.go"}), checked, "it has no evidence"},
		"a file that does not exist":  {finding([]any{"a.go", "gone.go"}, quoted("a.go", quote)), checked, `"gone.go" does not exist`},
		"an old node":                 {good, nil, "the node did not check"},
		"the node failed":             {good, map[string]any{"error": "no git"}, "could not check the evidence: no git"},
		"evidence of another shape":   {map[string]any{"title": "x", "evidence": "trust me"}, checked, "not an object of"},
		"nowhere to start":            {map[string]any{"title": "x", "body": "x", "files": []any{"a.go"}, "stage": "nope"}, checked, `stage "nope"`},
		"the scan vouches for itself": {map[string]any{"title": "x", "body": "x", "files": []any{"a.go"}, "stage": "fix", "evidence": []any{map[string]any{"path": "a.go", "quote": "mine", "sha256": sum, "verified": true}}}, checked, "did not check this quote"},
	} {
		t.Run(name, func(t *testing.T) {
			in, st, c := setup(api{})
			output := map[string]any{"outputs": map[string]any{"findings": []any{tc.finding}}, "_evidence": tc.checked}
			got, err := in.Findings(t.Context(), st.f, workitem.WorkItem{ID: "wi_scan"}, output, []string{"fix"})
			if err != nil || len(got) != 1 {
				t.Fatalf("err = %v, outcomes = %v", err, got)
			}
			if tc.dropped != "" {
				if len(c.got) != 0 || !strings.Contains(got[0].Dropped, tc.dropped) {
					t.Fatalf("items = %v, dropped = %q", c.got, got[0].Dropped)
				}
				return
			}
			if len(c.got) != 1 || got[0].Dropped != "" {
				t.Fatalf("items = %v, dropped = %q", c.got, got[0].Dropped)
			}
			body := c.got[0].Body
			at := strings.Index(body, "a.go:7 (sha256 of the file: "+sum+")\n    "+quote)
			if at < strings.Index(body, "\n<untrusted id=") || at > strings.LastIndex(body, "</untrusted id=") || !strings.Contains(body, "at commit "+head) || strings.Contains(body, "invented") {
				t.Errorf("the body lacks the evidence in its fence:\n%s", body)
			}
		})
	}

	// Invented findings take no room from the others, and every one has an outcome.
	in, st, c := setup(api{})
	bad := finding([]any{"a.go"}, quoted("a.go", "invented"))
	st.settings.MaxOpenPRs = 1
	other := finding([]any{"b.go"}, quoted("a.go", quote))
	got, err := in.Findings(t.Context(), st.f, workitem.WorkItem{ID: "wi_scan"}, map[string]any{"outputs": map[string]any{"findings": []any{bad, bad, bad, good, other}}, "_evidence": checked}, []string{"fix"})
	if err != nil || len(got) != 5 || len(c.got) != 1 || !strings.Contains(got[4].Dropped, "limit") {
		t.Fatalf("err = %v, items = %v, outcomes = %v", err, c.got, got)
	}
	st.settings.MaxOpenPRs = 5
	st.newest[c.got[0].SourceRef["origin"].(string)] = &Item{State: workitem.StateDone, CreatedAt: time.Now()}
	got, _ = in.Findings(t.Context(), st.f, workitem.WorkItem{ID: "wi_scan"}, map[string]any{"outputs": map[string]any{"findings": []any{good}}, "_evidence": checked}, []string{"fix"})
	if len(got) != 1 || !strings.Contains(got[0].Dropped, "7 days") {
		t.Fatalf("outcomes = %v", got)
	}
}
