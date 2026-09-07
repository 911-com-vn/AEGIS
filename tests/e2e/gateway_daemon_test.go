//go:build e2e
// +build e2e

// Package e2e contains end-to-end tests that spawn real F1 daemon + NATS.
// Run via: go test -tags=e2e ./tests/e2e/...
package e2e

import (
	"os/exec"
	"testing"
	"time"
)

func TestE2EGatewayWithF1Daemon(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping e2e in short mode")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker not available")
	}

	// Start NATS
	runCmd(t, "docker", "run", "-d", "--name", "aegis-nats-e2e", "-p", "14222:4222", "nats:2.10", "-js")
	defer runCmd(t, "docker", "rm", "-f", "aegis-nats-e2e")
	time.Sleep(3 * time.Second)

	// Verify NATS ready by tailing logs
	out, err := exec.Command("docker", "logs", "aegis-nats-e2e").CombinedOutput()
	if err != nil {
		t.Fatalf("nats logs: %v: %s", err, out)
	}
	if !contains(string(out), "Server is ready") {
		t.Fatalf("nats not ready: %s", out)
	}

	// (Stub) — full e2e with F1 daemon goes here. The actual workflow:
	//   1. Run `node node-daemon/daemon.mjs` in background, pointed at NATS
	//   2. Run Gateway binary in background, pointed at NATS
	//   3. Open SSE client, verify it receives events from the daemon
	// For F2, this test stub validates environment only.
	t.Log("e2e environment ready; full daemon-spawn test deferred to F2 final verification")
}

func runCmd(t *testing.T, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Logf("runCmd %s %v: %v: %s", name, args, err, out)
	}
	return string(out)
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
