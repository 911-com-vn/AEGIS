package definition

import "testing"

func TestNormalizeCondition(t *testing.T) {
	op, val, changes, err := NormalizeCondition(">=", 60.0)
	if err != nil || op != "≥" || val != "60" || len(changes) != 2 {
		t.Fatalf("unexpected normalization: op=%q val=%#v changes=%+v err=%v", op, val, changes, err)
	}
	op, val, _, err = NormalizeCondition("in", 42)
	if err != nil || op != "in" {
		t.Fatalf("expected scalar wrapped for 'in', got %q %#v %v", op, val, err)
	}
	arr, ok := val.([]string)
	if !ok || len(arr) != 1 || arr[0] != "42" {
		t.Fatalf("expected []string{\"42\"}, got %#v", val)
	}
	// Booleans stay booleans.
	_, bval, _, err := NormalizeCondition("is", true)
	if err != nil || bval != true {
		t.Fatalf("expected bool preserved, got %#v %v", bval, err)
	}
	// Ambiguous equality operators must fail closed.
	if _, _, _, err := NormalizeCondition("==", "foo"); err == nil {
		t.Fatal("expected ambiguous '==' rejected")
	}
}
