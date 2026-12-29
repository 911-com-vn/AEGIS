package pages

import (
	"slices"
	"strings"
	"testing"
)

func TestNormalizePath(t *testing.T) {
	for in, want := range map[string]string{
		"a.md": "a.md", " Deploy/./Rollback.MD ": "deploy/rollback.md", "a//b.md": "a/b.md",
	} {
		if got, err := NormalizePath(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{"", "a", "a.txt", ".md", "/etc/a.md", "../a.md", "a/../b.md", "a/../../b.md", `a\b.md`, `..\a.md`, "%2e%2e/a.md",
		"a/.git/b.md", "a\x00.md", "a\n.md", "c:/a.md", "~/a.md", "a?.md", "ａ.md", strings.Repeat("a", 200) + ".md", "1/2/3/4/5/6/7/8/9.md"} {
		if got, err := NormalizePath(in); err == nil {
			t.Errorf("%q became %q", in, got)
		}
	}
}

func TestDiff(t *testing.T) {
	lines := func(d []DiffLine) (out []string) {
		for _, l := range d {
			out = append(out, l.Op+l.Text)
		}
		return out
	}
	from := "1\n2\n3\n4\n5\n6\n7\n8\n"
	if got := lines(Diff(from, "1\n2\n3\n4\n5\nsix\n7\n8\nnine\n")); !slices.Equal(got, []string{"@2", " 3", " 4", " 5", "-6", "+six", " 7", " 8", "+nine"}) {
		t.Errorf("%q", got)
	}
	if got := lines(Diff("", "a\n")); !slices.Equal(got, []string{"+a"}) {
		t.Errorf("new page: %q", got)
	}
	if got := lines(Diff(from, from)); !slices.Equal(got, []string{"@8"}) {
		t.Errorf("no change: %q", got)
	}
	big := Diff(strings.Repeat("a\n", 3000), strings.Repeat("b\n", 3000))
	if len(big) != 6000 {
		t.Errorf("large diff has %d lines", len(big))
	}
}
