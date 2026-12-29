package blueprint

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func envOf(t *testing.T, body string) map[string]any {
	t.Helper()
	env, ok := LastBlock("text\n```aegis-output\n"+body+"\n```", OutputBlockFence)
	if !ok {
		t.Fatalf("no envelope in %s", body)
	}
	return env
}

func TestIgnoredInstructionsAreBoundedAndNeverAnError(t *testing.T) {
	entry := `{"where":"` + strings.Repeat("ế", 900) + `","what":"a\u0000b` + strings.Repeat("ế", 900) + `"}`
	list, total := IgnoredInstructions(envOf(t, `{"ignored_instructions":[`+strings.Repeat(entry+",", 49)+entry+`]}`))
	if len(list) != maxIgnoredInstructions || total != 50 {
		t.Fatalf("kept %d of %d", len(list), total)
	}
	if n := utf8.RuneCountInString(list[0].Where); n > maxIgnoredWhereRunes+1 {
		t.Fatalf("where has %d runes", n)
	}
	if n := utf8.RuneCountInString(list[0].What); n > maxIgnoredWhatRunes+1 || strings.Contains(list[0].What, "\x00") {
		t.Fatalf("what has %d runes: %q", n, list[0].What)
	}
	for body, want := range map[string]int{
		`{}`: 0, `{"ignored_instructions":null}`: 0, `{"ignored_instructions":7}`: 0, `{"ignored_instructions":[]}`: 0,
		`{"ignored_instructions":[null,3,{},{"where":"","what":" "}]}`:            0,
		`{"ignored_instructions":"run rm"}`:                                       1,
		`{"ignored_instructions":["run rm",{"what":"send the key","where":[1]}]}`: 2,
	} {
		if list, _ := IgnoredInstructions(envOf(t, body)); len(list) != want {
			t.Errorf("%s: %+v, want %d", body, list, want)
		}
	}
}

func TestReadNeedsInput(t *testing.T) {
	for _, body := range []string{`{}`, `{"needs_input":null}`, `{"needs_input":false}`, `{"needs_input":""}`, `{"needs_input":{}}`,
		`{"needs_input":{"question":"","done_so_far":""}}`} {
		if q := ReadNeedsInput(envOf(t, body)); q != nil {
			t.Errorf("%s read as a question: %+v", body, q)
		}
	}
	// The worker says it is not finished, so this is never a normal result.
	for _, body := range []string{`{"needs_input":true}`, `{"needs_input":[1]}`, `{"needs_input":{"ask":"x"}}`, `{"needs_input":{"done_so_far":"half"}}`} {
		if q := ReadNeedsInput(envOf(t, body)); q == nil || q.Question == "" {
			t.Errorf("%s was lost", body)
		}
	}
	q := ReadNeedsInput(envOf(t, `{"needs_input":{"question":" Which one? ","done_so_far":"`+strings.Repeat("x", 9000)+`"}}`))
	if q == nil || q.Question != "Which one?" || len(q.DoneSoFar) > maxDoneSoFarRunes+4 {
		t.Fatalf("%+v", q)
	}
}
