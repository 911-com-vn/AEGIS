// Command aegis-runner executes one isolated job under Landlock path isolation
// (DF-01, fail-closed exit 125) and deferred PR_SET_DUMPABLE=0 hardening (DF-02).
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/aegis/aegis/internal/sandbox/hardening"
	"github.com/aegis/aegis/internal/sandbox/landlock"
)

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func main() {
	var home, cwd string
	var roFiles multiFlag
	var enableLandlock bool
	flag.StringVar(&home, "home", os.Getenv("HOME"), "sandbox HOME directory")
	flag.StringVar(&cwd, "cwd", ".", "job working directory")
	flag.Var(&roFiles, "ro-file", "read-only per-job file (e.g. tunnel token)")
	flag.BoolVar(&enableLandlock, "landlock", false, "enforce Landlock path isolation (fail-closed exit 125)")
	flag.Parse()

	args := flag.Args()
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: aegis-runner [flags] -- <cmd> [args...]")
		os.Exit(2)
	}
	if enableLandlock {
		cfg := landlock.DefaultConfig(home, cwd, roFiles...)
		if err := landlock.Restrict(cfg); err != nil {
			fmt.Fprintf(os.Stderr, "aegis-runner: landlock failed: %v\n", err)
			os.Exit(landlock.ExitCodeLandlockFailed)
		}
	}
	_ = hardening.DisableDumpable()

	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = cwd
	// DF-01: confine temp directories to the job's writable cwd (matches Dify runtime).
	cmd.Env = append(os.Environ(), "TMPDIR="+cwd, "TMP="+cwd, "TEMP="+cwd)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			os.Exit(exitErr.ExitCode())
		}
		fmt.Fprintf(os.Stderr, "aegis-runner: exec failed: %v\n", err)
		os.Exit(1)
	}
}
