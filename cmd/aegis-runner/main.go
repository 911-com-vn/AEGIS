// Command aegis-runner executes one isolated job under Landlock path isolation
// (DF-01, fail-closed exit 125) and deferred PR_SET_DUMPABLE=0 hardening (DF-02).
package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/aegis/aegis/internal/sandbox/hardening"
	"github.com/aegis/aegis/internal/sandbox/jobmode"
	"github.com/aegis/aegis/internal/sandbox/landlock"
	"github.com/aegis/aegis/internal/sandbox/sanitize"
)

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func main() {
	var home, cwd, modeRaw string
	var roFiles, passEnv multiFlag
	var enableLandlock bool
	flag.StringVar(&home, "home", os.Getenv("HOME"), "sandbox HOME directory")
	flag.StringVar(&cwd, "cwd", ".", "job working directory")
	flag.StringVar(&modeRaw, "mode", "pty", "execution mode: pty or stdio")
	flag.Var(&roFiles, "ro-file", "read-only per-job file (e.g. tunnel token)")
	flag.BoolVar(&enableLandlock, "landlock", false, "enforce Landlock path isolation (fail-closed exit 125)")
	flag.Var(&passEnv, "env", "name of a variable to pass to the job, besides the basic ones")
	flag.Parse()
	mode, err := jobmode.Parse(modeRaw)
	if err != nil {
		fmt.Fprintf(os.Stderr, "aegis-runner: %v\n", err)
		os.Exit(2)
	}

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
	// The job's environment is filtered, so it must not be able to read this
	// process's own one back from /proc.
	if err := hardening.DisableDumpable(); err != nil {
		fmt.Fprintf(os.Stderr, "aegis-runner: hardening failed: %v\n", err)
		os.Exit(landlock.ExitCodeLandlockFailed)
	}

	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = cwd
	cmd.Env = jobEnv(os.Environ(), home, cwd, passEnv)
	if mode.AcceptsInput() {
		cmd.Stdin = os.Stdin
		var outBuf bytes.Buffer
		cmd.Stdout = &sanitizingWriter{dst: os.Stdout, buf: &outBuf}
		cmd.Stderr = &sanitizingWriter{dst: os.Stderr, buf: &bytes.Buffer{}}
	} else {
		// stdio mode: /dev/null stdin and clean separated stdout/stderr pipes (DF-04).
		cmd.Stdin = nil
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
	}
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

type sanitizingWriter struct {
	dst io.Writer
	buf *bytes.Buffer
}

func (w *sanitizingWriter) Write(p []byte) (int, error) {
	cleaned := sanitize.SanitizePTY(string(p))
	_, err := io.WriteString(w.dst, cleaned)
	if err != nil {
		return 0, err
	}
	return len(p), nil
}
