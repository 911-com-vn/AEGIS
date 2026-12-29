// Command aegis-runner executes one isolated job under Landlock path isolation
// (DF-01, fail-closed exit 125) and deferred PR_SET_DUMPABLE=0 hardening (DF-02).
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/aegis/aegis/internal/sandbox/hardening"
	"github.com/aegis/aegis/internal/sandbox/landlock"
)

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func main() {
	var home, cwd string
	var roFiles, passEnv, roDirs, rwDirs, scratch, rwFiles multiFlag
	var enableLandlock, inheritEnv bool
	flag.StringVar(&home, "home", os.Getenv("HOME"), "sandbox HOME directory")
	flag.StringVar(&cwd, "cwd", ".", "job working directory")
	flag.Var(&roFiles, "ro-file", "read-only per-job file (e.g. tunnel token)")
	flag.BoolVar(&enableLandlock, "landlock", false, "enforce Landlock path isolation (fail-closed exit 125)")
	flag.Var(&passEnv, "env", "name of a variable to pass to the job, besides the basic ones")
	flag.Var(&roDirs, "ro", "extra read-only directory")
	flag.Var(&rwDirs, "rw", "extra shared directory to read and write")
	flag.Var(&scratch, "scratch", "extra directory private to the job, to read and write")
	flag.Var(&rwFiles, "rw-file", "extra file to read and write")
	flag.BoolVar(&inheritEnv, "inherit-env", false, "pass the whole environment, HOME and TMPDIR included")
	flag.Parse()

	args := flag.Args()
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: aegis-runner [flags] -- <cmd> [args...]")
		os.Exit(2)
	}
	if enableLandlock {
		cfg := landlock.DefaultConfig(home, cwd, roFiles...)
		cfg.ROPaths = append(cfg.ROPaths, roDirs...)
		cfg.RWPaths = rwDirs
		cfg.Scratch = scratch
		cfg.RWDevFile = append(cfg.RWDevFile, rwFiles...)
		if err := landlock.Restrict(cfg); err != nil {
			fmt.Fprintf(os.Stderr, "aegis-runner: landlock failed: %v\n", err)
			os.Exit(landlock.ExitCodeLandlockFailed)
		}
	}
	// The job's environment is filtered, so it must not be able to read this
	// process's own one back from /proc.
	if err := hardening.DisableDumpable(); err != nil {
		fmt.Fprintf(os.Stderr, "aegis-runner: hardening failed: %v\n", err)
		os.Exit(landlock.ExitCodeLandlockFailed)
	}

	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = cwd
	// -inherit-env is for a caller that has already chosen the environment.
	if inheritEnv {
		cmd.Env = os.Environ()
	} else {
		cmd.Env = jobEnv(os.Environ(), home, cwd, passEnv)
	}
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

// basicEnv is what a job needs to run at all. It holds no credentials: anything
// else, proxy settings included, has to be named with -env.
var basicEnv = []string{"PATH", "LANG", "LANGUAGE", "TERM", "TZ", "USER", "LOGNAME", "SHELL"}

// jobEnv builds the job's environment from the runner's. HOME is the sandbox
// home, and temporary files go to the job's writable cwd (DF-01).
func jobEnv(environ []string, home, cwd string, pass []string) []string {
	var env []string
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if slices.Contains(basicEnv, name) || strings.HasPrefix(name, "LC_") || slices.Contains(pass, name) {
			env = append(env, kv)
		}
	}
	// Later entries win, so these override anything passed through.
	return append(env, "HOME="+home, "TMPDIR="+cwd, "TMP="+cwd, "TEMP="+cwd)
}
