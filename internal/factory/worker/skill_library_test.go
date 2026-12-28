package worker

import (
	"errors"
	"testing"
)

func TestLocalSkillLibraryImmutableRevisionsAndProtection(t *testing.T) {
	lib := NewLocalSkillLibrary(t.TempDir())
	r1, err := lib.Publish("sk-review", []byte("bundle-v1"))
	if err != nil || r1.Revision != 1 {
		t.Fatalf("publish r1: %+v err=%v", r1, err)
	}
	if _, err := lib.Install("agent_a", "sk-review", 1, ""); err != nil {
		t.Fatalf("install r1: %v", err)
	}
	r2, err := lib.Publish("sk-review", []byte("bundle-v2"))
	if err != nil || r2.Revision != 2 {
		t.Fatalf("publish r2: %+v err=%v", r2, err)
	}
	if latest, ok := lib.UpdateAvailable("agent_a", "sk-review"); !ok || latest != 2 {
		t.Fatalf("expected update to rev 2, got %d %v", latest, ok)
	}
	// Locally modified file must never be overwritten.
	if _, err := lib.Install("agent_a", "sk-review", 2, "tampered-sha"); !errors.Is(err, ErrLocalModification) {
		t.Fatalf("expected ErrLocalModification, got %v", err)
	}
	// Unmodified copy updates cleanly.
	inst, err := lib.Install("agent_a", "sk-review", 2, r1.SHA256)
	if err != nil || inst.Revision != 2 {
		t.Fatalf("upgrade failed: %+v err=%v", inst, err)
	}
}

func TestLocalSkillLibrary_RejectsPathTraversal(t *testing.T) {
	lib := NewLocalSkillLibrary(t.TempDir())
	for _, bad := range []string{"", "..", "../escape", "a/../../b", `a\..\b`, ".hidden", "skill with space"} {
		if _, err := lib.Publish(bad, []byte("evil")); !errors.Is(err, ErrInvalidSkillID) {
			t.Fatalf("Publish(%q) err=%v, want ErrInvalidSkillID", bad, err)
		}
	}
}
