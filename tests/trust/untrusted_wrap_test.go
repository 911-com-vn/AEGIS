package trust_test

import (
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/stream"
)

// S8 — every RunResult is wrapped in <aegis-untrusted-output> for
// agent consumers. Verified end-to-end here from the test package.
func TestUntrustedWrapperRoundTrip(t *testing.T) {
	raw, err := stream.MarshalForAgent(map[string]string{"x": "y"})
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if !strings.Contains(s, "<aegis-untrusted-output>") {
		t.Errorf("missing header: %s", s)
	}
	if !strings.Contains(s, "</aegis-untrusted-output>") {
		t.Errorf("missing footer: %s", s)
	}
}

func TestHumanWrapperAbsent(t *testing.T) {
	raw, err := stream.MarshalForHuman(map[string]string{"x": "y"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "aegis-untrusted-output") {
		t.Errorf("human should NOT contain wrapper")
	}
}
