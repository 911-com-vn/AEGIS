package approval

import "testing"

func TestNotificationRegistryDedupAndAway(t *testing.T) {
	r := NewNotificationRegistry()
	if r.ShouldNotify("a1", false) {
		t.Fatal("must not notify when user active")
	}
	if !r.ShouldNotify("a1", true) || r.ShouldNotify("a1", true) {
		t.Fatal("must notify once when away")
	}
}
