package jobmode

import "testing"

func TestParseAndEOF(t *testing.T) {
	m, err := Parse("")
	if err != nil || m != ModePTY || !m.AcceptsInput() {
		t.Fatalf("expected default pty, got %v err=%v", m, err)
	}
	m, err = Parse("STDIO")
	if err != nil || m != ModeStdio || m.AcceptsInput() {
		t.Fatalf("expected stdio without input, got %v err=%v", m, err)
	}
	if m.CompleteOnBothEOF(true, false) || !m.CompleteOnBothEOF(true, true) {
		t.Fatal("stdio must wait for both stdout and stderr EOF")
	}
	if _, err := Parse("bogus"); err == nil {
		t.Fatal("expected invalid mode rejected")
	}
}
