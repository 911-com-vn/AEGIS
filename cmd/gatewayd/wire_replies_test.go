package main

import (
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/budget"
)

func TestLoopbackAPIBaseRefusesRemoteHosts(t *testing.T) {
	if got := loopbackAPIBase("http://127.0.0.1:9/"); got != "http://127.0.0.1:9" {
		t.Errorf("loopback = %q", got)
	}
	for _, raw := range []string{"", "https://api.example.com", "http://localhost.example.com", "http://10.0.0.1", "://"} {
		if got := loopbackAPIBase(raw); got != "" {
			t.Errorf("%q accepted as %q; the provider token would leave this machine", raw, got)
		}
	}
}

func TestReplyForNamesTheFailure(t *testing.T) {
	kind, body := replyFor(replyEvent{
		workItemID: "wi_1", typ: "work_item.transition",
		payload: map[string]any{"to_state": "blocked", "reason": "dispatch_failed"},
	})
	if kind != "error" || !strings.Contains(body, "blocked (dispatch_failed)") {
		t.Fatalf("kind=%s body=%q", kind, body)
	}
}

func TestSpendObserverCountsEachRunOnce(t *testing.T) {
	var got []float64
	o := &spendObserver{seen: map[string]bool{}, record: func(_ string, c float64) { got = append(got, c) }}
	o.Observe(budget.RunEvent{RunID: "run_1"})
	o.Observe(budget.RunEvent{RunID: "run_1", CostUSD: 0.5})
	o.Observe(budget.RunEvent{RunID: "run_1", CostUSD: 0.5}) // redelivery
	if len(got) != 1 || got[0] != 0.5 {
		t.Fatalf("recorded %v", got)
	}
}

func TestAQuestionIsShownOnlyToTheFactorysOwnPeople(t *testing.T) {
	user := func(login string) string { return `{"user":{"login":"` + login + `","type":"User"}}` }
	sent := func(sender, rest string) string {
		return `{"sender":{"login":"` + sender + `","type":"User"}` + rest + `}`
	}
	for name, tc := range map[string]struct {
		source, delivery string
		want             bool
	}{
		"own issue":                        {"github", sent("Owner", `,"issue":`+user("owner")), true},
		"issue of a stranger":              {"github", sent("eve", `,"issue":`+user("eve")), false},
		"stranger's issue, own label":      {"github", sent("owner", `,"issue":`+user("eve")), false},
		"stranger's comment, own issue":    {"github", sent("eve", `,"issue":`+user("owner")+`,"comment":`+user("eve")), false},
		"stranger's pull request reviewed": {"github", sent("owner", `,"pull_request":`+user("eve")+`,"review":`+user("owner")), false},
		"unknown author":                   {"github", sent("owner", `,"issue":{}`), false},
		"bot":                              {"github", `{"sender":{"login":"owner","type":"Bot"}}`, false},
		"no payload":                       {"github", "", false},
		"slack":                            {"slack", "{}", true},
		"gitlab":                           {"gitlab", "{}", false},
	} {
		if got := mayShowQuestion(tc.source, []byte(tc.delivery), []string{"owner"}); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
		if tc.source == "github" && mayShowQuestion(tc.source, []byte(tc.delivery), nil) {
			t.Errorf("%s: shown although the factory has no assigners", name)
		}
	}

	ev := replyEvent{workItemID: "wi_1", typ: "work_item.message", question: "Is KEY-123 right, @bob?"}
	if kind, body := replyFor(ev); kind != "question" || strings.Contains(body, "KEY-123") || !strings.Contains(body, "wi_1") {
		t.Errorf("kind=%s body=%q", kind, body)
	}
	ev.showQuestion = true
	if _, body := replyFor(ev); body != "AEGIS needs an answer: Is KEY-123 right, bob?" {
		t.Errorf("body=%q", body)
	}
}
