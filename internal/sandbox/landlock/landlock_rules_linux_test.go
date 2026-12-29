//go:build linux

package landlock

import (
	"os"
	"path/filepath"
	"testing"
)

// A rule the caller asked for that cannot be added must stop the job, not be
// left out quietly. Every case fails before the thread is restricted.
func TestRestrictFailsWhenARuleCannotBeAdded(t *testing.T) {
	if v, err := GetABIVersion(); err != nil || v < 1 {
		t.Skipf("kernel has no Landlock (abi=%d err=%v)", v, err)
	}
	home := t.TempDir()
	file := filepath.Join(home, "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(home, "missing")
	for name, cfg := range map[string]*Config{
		"missing read-only file":  {Home: home, ROFiles: []string{missing}},
		"missing read-write path": {Home: home, RWPaths: []string{missing}},
		"missing job dir":         {Home: home, JobDir: missing},
		// The kernel refuses directory rights on a plain file.
		"read-only dir that is a file": {Home: home, ROPaths: []string{file}},
	} {
		t.Run(name, func(t *testing.T) {
			if err := Restrict(cfg); err == nil {
				t.Fatal("Restrict succeeded")
			}
		})
	}
}
