package runlog

import (
	"errors"
	"strings"
	"testing"
)

func readAll(t *testing.T, s string, lines int) string {
	t.Helper()
	var b strings.Builder
	for line, char := 1, 0; ; {
		p, err := ReadPage(s, line, char, lines)
		if err != nil {
			t.Fatal(err)
		}
		if n := len([]rune(p.Text)); n > MaxPageChars || strings.Count(p.Text, "\n") > MaxPageLines {
			t.Fatalf("page of %d characters", n)
		}
		b.WriteString(p.Text)
		if p.EOF {
			return b.String()
		}
		if p.NextLine == line && p.NextChar == char {
			t.Fatal("no progress")
		}
		line, char = p.NextLine, p.NextChar
	}
}

func TestReadPageGivesEveryByteBack(t *testing.T) {
	for name, s := range map[string]string{
		"empty": "", "newlines": "\n\n\n", "short": "a\nb", "ends with newline": "một\nhai\n",
		"multi-byte": strings.Repeat("Đồng bộ 日本語 🚀\n", 5000), "exact page": strings.Repeat("x", MaxPageChars) + "\ny",
	} {
		for _, lines := range []int{0, 1, 7} {
			if got := readAll(t, s, lines); got != s {
				t.Errorf("%s, %d lines: %d bytes, want %d", name, lines, len(got), len(s))
			}
		}
	}
	for _, at := range [][2]int{{0, 0}, {3, 0}, {1, 2}, {1, -1}} {
		if _, err := ReadPage("a\nb", at[0], at[1], 0); !errors.Is(err, ErrPosition) {
			t.Errorf("%v: %v", at, err)
		}
	}
}

func TestSearchBounds(t *testing.T) {
	find := func(s, expr string, from, around int) ([]Match, bool) {
		t.Helper()
		p, err := Compile(expr)
		if err != nil {
			t.Fatal(err)
		}
		out, more, err := Search(t.Context(), s, p, from, around, MaxMatches)
		if err != nil {
			t.Fatal(err)
		}
		return out, more
	}
	long := strings.Repeat("đ", 100_000) + "NEEDLE" + strings.Repeat("x", 100_000)
	m, more := find("first\n"+long+"\nlast", "NEEDLE", 1, 5)
	if len(m) != 1 || more || m[0].Line != 2 || m[0].Char != 100_000 || !strings.Contains(m[0].Text, "NEEDLE") || len([]rune(m[0].Text)) > 410 ||
		len(m[0].Before) != 1 || m[0].Before[0] != "first" || len(m[0].After) != 1 || m[0].After[0] != "last" {
		t.Errorf("%+v %v", m, more)
	}
	// The place a match names can be read.
	if p, err := ReadPage("first\n"+long+"\nlast", m[0].Line, m[0].Char, 0); err != nil || !strings.HasPrefix(p.Text, "NEEDLE") {
		t.Errorf("%.20s %v", p.Text, err)
	}
	if m, more = find(strings.Repeat("a", 21), "a", 1, 0); len(m) != 20 || !more {
		t.Errorf("%d %v", len(m), more)
	}
	if m, more = find(strings.Repeat("a\n", 20), "^a$", 1, 0); len(m) != 20 || more {
		t.Errorf("%d %v", len(m), more)
	}
	if m, _ = find("a\na\na", "a", 3, 0); len(m) != 1 || m[0].Line != 3 {
		t.Errorf("%+v", m)
	}
	for _, bad := range []string{"", "(", `(a)\1`, strings.Repeat("a", 501)} {
		if _, err := Compile(bad); !errors.Is(err, ErrPattern) {
			t.Errorf("%.10q: %v", bad, err)
		}
	}
	heavy, err := Compile(`(\w{100}\W{100}){4}x`)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := Search(t.Context(), strings.Repeat("a", 8<<20), heavy, 1, 0, 20); !errors.Is(err, ErrTooHeavy) {
		t.Errorf("heavy pattern: %v", err)
	}
}

func TestPreview(t *testing.T) {
	head, tail := Preview(strings.Repeat("l\n", 100) + "1\n2\n3\n4\n5")
	if strings.Count(head, "\n") != 20 || tail != "1\n2\n3\n4\n5" {
		t.Errorf("%q %q", head, tail)
	}
	head, tail = Preview(strings.Repeat("é", 5000))
	if len([]rune(head)) != 1200 || len([]rune(tail)) != 1200 {
		t.Errorf("%d %d", len(head), len(tail))
	}
	if head, tail = Preview("abc"); head != "abc" || tail != "" {
		t.Errorf("%q %q", head, tail)
	}
}

func TestEventTextLeavesOutTheHarness(t *testing.T) {
	for _, tc := range []struct{ typ, data, want string }{
		{"stdout", `{"line":"hello"}`, "hello"},
		{"stdout", `{"messages":[{"role":"assistant","content":"hi"}]}`, "hi"},
		{"run.output.delta", `{"text":" pie"}`, " pie"},
		{"run.output.chunk", `{"content":{"type":"text","text":"c"}}`, "c"},
		{"run.tool.invoked", `{"tool":"Bash","input":"{\"command\":\"ls\"}"}`, `[tool] Bash {"command":"ls"}`},
		{"run.tool.invoked", `{"tool_name":"Bash","command":["ls","-l"]}`, `[tool] Bash ["ls","-l"]`},
		{"completed", `{"result_text":"done","harness_verify":{"hidden_ok":true,"output":"SECRET"}}`, "done"},
		{"stdout", `{"line":5,"text":"kept"}`, "kept"}, {"stdout", `nonsense`, ""},
	} {
		if got, _ := eventText(tc.typ, []byte(tc.data)); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.data, got, tc.want)
		}
	}
}
