package integration

import (
	"strings"
	"testing"
)

func TestAgentReplyText(t *testing.T) {
	for in, want := range map[string]string{
		"Red or blue?":                              "Red or blue?",
		"a@b.example or a & b, x < y?":              "a@b.example or a & b, x ‹ y?",
		"Ask @acme/admins, (@bob) and @@eve":        "Ask acme/admins, (bob) and eve",
		"\u200b@\u200bbob \\@amy":                   "bob amy",
		"&#64;bob &commat;amy":                      "&amp;#64;bob &amp;commat;amy",
		"see https://evil.example/?d=KEY now":       "see [link removed] now",
		"see www.evil.example/KEY now":              "see [link removed] now",
		"HTTP:\\/\\/evil.example/x":                 "[link removed]",
		"https://github.com@evil.example/KEY":       "[link removed]",
		"https://github.com.evil.example/KEY":       "[link removed]",
		"https://github.com/acme/app/pull/7":        "https://github.com/acme/app/pull/7",
		"![x](//evil.example/KEY)":                  "![x] (//evil.example/KEY)",
		"![x][y]\n\n[y]: //evil.example/KEY":        "![x] [y] [y]: //evil.example/KEY",
		"<img src=//evil.example/KEY> <!channel>":   "‹img src=//evil.example/KEY› ‹!channel›",
		"_https://evil.example/KEY_ C:\\AEGIS C:/x": "_[link removed] C:\\AEGIS C:/x",
		"Well?\n/merge\n# Title":                    "Well? /merge # Title",
	} {
		if got := AgentReplyText(in); got != want {
			t.Errorf("%q:\n got %q\nwant %q", in, got, want)
		}
	}
	if got := []rune(AgentReplyText(strings.Repeat("é", 5000))); len(got) > 520 || !strings.HasSuffix(string(got), "(cut)") {
		t.Errorf("%d characters", len(got))
	}
}
