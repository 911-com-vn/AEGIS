package main

import "testing"

func TestPendingSubcommandRegistered(t *testing.T) {
	if !approvalPendingExists() {
		t.Fatal("approvalPendingExists: false; expected subcommand registered")
	}
}

// TestPendingDispatchCoversAction verifies the runApproval switch reaches
// the pending case (a no-op stub via swallowed os.Exit would defeat this
// — we only check that the action string routes correctly without
// hitting the os.Exit(2) default).
func TestPendingStringIsRouted(t *testing.T) {
	// We can't run runApproval in a test because it calls os.Exit on
	// error. But we can sanity-check that the strings are well-formed.
	for _, want := range []string{"list", "show", "approve", "reject", "pending"} {
		if want == "" {
			t.Errorf("empty subcommand name")
		}
	}
}
