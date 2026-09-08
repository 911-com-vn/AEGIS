package stream

import (
	"strings"
	"testing"
)

func TestMarshalForAgent(t *testing.T) {
	v := map[string]any{"output": "raw text"}
	b, err := MarshalForAgent(v)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if !strings.HasPrefix(s, "<aegis-untrusted-output>\n") {
		t.Errorf("missing header: %s", s)
	}
	if !strings.HasSuffix(s, "\n</aegis-untrusted-output>") {
		t.Errorf("missing footer: %s", s)
	}
	if !strings.Contains(s, "raw text") {
		t.Errorf("body missing: %s", s)
	}
}

func TestMarshalForHuman(t *testing.T) {
	v := map[string]any{"output": "raw text"}
	b, err := MarshalForHuman(v)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "aegis-untrusted-output") {
		t.Errorf("human should NOT be wrapped: %s", b)
	}
}

func TestSendAsAgentSwitches(t *testing.T) {
	v := map[string]any{"x": "y"}
	a, err := SendAsAgent(v, true)
	if err != nil {
		t.Fatal(err)
	}
	h, err := SendAsAgent(v, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(h), "aegis-untrusted-output") {
		t.Errorf("human via SendAsAgent got wrapper")
	}
	if !strings.HasPrefix(string(a), "<aegis-untrusted-output>") {
		t.Errorf("agent via SendAsAgent missing wrapper")
	}
}
