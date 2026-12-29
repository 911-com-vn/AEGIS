//go:build linux

package landlock

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// Landlock confines one thread, and Go moves goroutines between threads. A
// caller of Restrict must stay on the confined one, or what it opens and starts
// afterwards is sometimes not confined at all.
func TestRestrictKeepsTheCallerConfined(t *testing.T) {
	if home := os.Getenv("LL_HOME"); home != "" {
		restrictAndProbe(home, os.Getenv("LL_OUTSIDE"))
		return
	}
	if v, err := GetABIVersion(); err != nil || v < 1 {
		t.Skipf("kernel has no Landlock (abi=%d err=%v)", v, err)
	}
	home, outside := t.TempDir(), filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestRestrictKeepsTheCallerConfined$")
	cmd.Env = append(os.Environ(), "LL_HOME="+home, "LL_OUTSIDE="+outside, "GOMAXPROCS=8")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// restrictAndProbe runs in a child process, because Restrict cannot be undone.
func restrictAndProbe(home, outside string) {
	for range 32 { // other goroutines, so that the caller gets rescheduled
		go func() {
			for {
				runtime.Gosched()
			}
		}()
	}
	if err := Restrict(&Config{Home: home}); err != nil {
		fmt.Println("restrict:", err)
		os.Exit(1)
	}
	const tries = 2000
	escaped := 0
	for range tries {
		runtime.Gosched()
		if f, err := os.Open(outside); err == nil {
			escaped++
			_ = f.Close()
		}
	}
	if escaped > 0 {
		fmt.Printf("read outside the sandbox %d of %d times\n", escaped, tries)
		os.Exit(1)
	}
	os.Exit(0)
}
