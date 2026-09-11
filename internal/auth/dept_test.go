package auth

import (
	"context"
	"testing"
)

func TestDeptFromGroups(t *testing.T) {
	if got := DeptFromGroups(nil); got != "dpt_default" {
		t.Fatalf("nil: %q", got)
	}
	if got := DeptFromGroups([]string{"eng", "dpt_sales", "dpt_ops"}); got != "dpt_sales" {
		t.Fatalf("first dpt_*: %q", got)
	}
	if got := DeptFromGroups([]string{"DPT_ENG"}); got != "dpt_default" {
		t.Fatalf("wrong case must not match: %q", got)
	}
}

func TestMockVerifyBackfillsDeptID(t *testing.T) {
	m := NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud")
	tok, err := m.Issue(Principal{
		ID:     "usr_test",
		Kind:   KindHuman,
		Groups: []string{"dpt_eng"},
	})
	if err != nil {
		t.Fatal(err)
	}
	p, err := m.Verify(context.Background(), tok)
	if err != nil {
		t.Fatal(err)
	}
	if p.DeptID != "dpt_eng" {
		t.Fatalf("DeptID=%q", p.DeptID)
	}
}
