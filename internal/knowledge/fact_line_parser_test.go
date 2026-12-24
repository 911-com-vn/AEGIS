package knowledge

import "testing"

func TestParseMemoryFactLines(t *testing.T) {
	md := "- keep R7 intact <!-- a1 -->\n```\n- ignored inside fence\n```\n- second fact\n"
	facts := ParseMemoryFactLines(md)
	if len(facts) != 2 || facts[0].Anchor != "a1" || facts[0].Text != "keep R7 intact" {
		t.Fatalf("unexpected facts: %+v", facts)
	}
}
