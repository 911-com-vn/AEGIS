package selfimprove

import (
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/factory/definition"
)

func TestApplyDiff(t *testing.T) {
	files := []definition.File{
		{Path: "factory.yaml", Content: "name: x\n"},
		{Path: "workers/a/worker.md", Content: "one\ntwo\nthree\ntwo\nfour\n"},
		{Path: "workers/b/worker.md", Content: "gone\n"},
	}
	get := func(fs []definition.File, path string) string {
		for _, f := range fs {
			if f.Path == path {
				return f.Content
			}
		}
		return "(none)"
	}
	h := "--- a/workers/a/worker.md\n+++ b/workers/a/worker.md\n"
	for name, tc := range map[string]struct{ diff, path, want, err string }{
		"wrong line numbers": {h + "@@ -90,2 +90,3 @@\n one\n+new\n two\n", "workers/a/worker.md", "one\nnew\ntwo\nthree\ntwo\nfour\n", ""},
		"no line numbers":    {h + "@@\n three\n-two\n+2\n", "workers/a/worker.md", "one\ntwo\nthree\n2\nfour\n", ""},
		"the hint decides":   {h + "@@ -4 +4 @@\n-two\n+2\n", "workers/a/worker.md", "one\ntwo\nthree\n2\nfour\n", ""},
		"two hunks":          {h + "@@ -1 +1 @@\n-one\n+1\n@@ -5 +5 @@\n-four\n+4", "workers/a/worker.md", "1\ntwo\nthree\ntwo\n4\n", ""},
		"new file":           {"--- /dev/null\n+++ b/skills/s/SKILL.md\n@@ -0,0 +1,2 @@\n+a\n+b\n", "skills/s/SKILL.md", "a\nb\n", ""},
		"deleted file":       {"--- a/workers/b/worker.md\n+++ /dev/null\n@@ -1 +0,0 @@\n-gone\n", "workers/b/worker.md", "(none)", ""},
		"not clear":          {h + "@@ -9 +9 @@\n-two\n+2\n", "", "", "more than once"},
		"not there":          {h + "@@ -1 +1 @@\n-nine\n+9\n", "", "", "not there"},
		"protected":          {"--- a/factory.yaml\n+++ b/factory.yaml\n@@ -1 +1 @@\n-name: x\n+name: y\n", "", "", "allowlist"},
		"exists already":     {"--- /dev/null\n+++ b/workers/a/worker.md\n@@ -0,0 +1 @@\n+a\n", "", "", "against"},
		"nothing":            {"just words", "", "", "changes nothing"},
	} {
		t.Run(name, func(t *testing.T) {
			out, err := ApplyDiff(files, tc.diff)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := get(out, tc.path); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
			if get(out, "factory.yaml") != "name: x\n" {
				t.Error("another file changed")
			}
		})
	}
}
