package main

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

// The test binary stands in for aegis-runner when AEGIS_RUNNER_MAIN is set.
func TestMain(m *testing.M) {
	if os.Getenv("AEGIS_RUNNER_MAIN") == "1" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// envSeenByJob runs env(1) under the runner and returns what the job saw.
func envSeenByJob(t *testing.T, flags ...string) (map[string]string, string, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs env(1)")
	}
	home, cwd := t.TempDir(), t.TempDir()
	args := append([]string{"-home", home, "-cwd", cwd}, flags...)
	cmd := exec.Command(os.Args[0], append(args, "--", "env")...)
	cmd.Env = []string{
		"AEGIS_RUNNER_MAIN=1", "PATH=" + os.Getenv("PATH"), "HOME=/root/of/caller",
		"LANG=C.UTF-8", "LC_ALL=C", "DATABASE_URL=postgres://secret", "AEGIS_API_TOKEN=secret",
		"WANTED=yes",
	}
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		k, v, _ := strings.Cut(line, "=")
		env[k] = v
	}
	return env, home, cwd
}

func TestJobDoesNotInheritTheCallersEnvironment(t *testing.T) {
	env, home, cwd := envSeenByJob(t)
	for _, k := range []string{"DATABASE_URL", "AEGIS_API_TOKEN", "WANTED", "AEGIS_RUNNER_MAIN"} {
		if v, ok := env[k]; ok {
			t.Errorf("job got %s=%q", k, v)
		}
	}
	want := map[string]string{"HOME": home, "TMPDIR": cwd, "LANG": "C.UTF-8", "LC_ALL": "C", "PATH": os.Getenv("PATH")}
	for k, v := range want {
		if env[k] != v {
			t.Errorf("job %s=%q, want %q", k, env[k], v)
		}
	}
}

func TestJobGetsTheVariablesNamedWithEnvFlag(t *testing.T) {
	env, _, _ := envSeenByJob(t, "-env", "WANTED", "-env", "NOT_SET")
	if env["WANTED"] != "yes" {
		t.Errorf("WANTED=%q", env["WANTED"])
	}
	if _, ok := env["NOT_SET"]; ok {
		t.Error("an unset variable was passed to the job")
	}
}

// Inside a worker container the environment was already chosen by the node, and
// the agent needs all of it, its own HOME included.
func TestInheritEnvLeavesTheEnvironmentAsItIs(t *testing.T) {
	env, _, _ := envSeenByJob(t, "-inherit-env")
	for k, v := range map[string]string{"AEGIS_API_TOKEN": "secret", "HOME": "/root/of/caller"} {
		if env[k] != v {
			t.Errorf("job %s=%q, want %q", k, env[k], v)
		}
	}
	if v, ok := env["TMPDIR"]; ok {
		t.Errorf("job got TMPDIR=%q", v)
	}
}
