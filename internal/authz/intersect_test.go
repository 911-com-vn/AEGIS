package authz

import (
	"context"
	"errors"
	"testing"
)

type fakeIDP struct{ current map[string][]string }

func (f *fakeIDP) GetPrincipalFlags(_ context.Context, id string) ([]string, error) {
	v, ok := f.current[id]
	if !ok {
		return nil, errors.New("not found")
	}
	return v, nil
}

func TestIntersectReducesFlagsOnRevoke(t *testing.T) {
	idp := &fakeIDP{current: map[string][]string{"usr_alice": {"agent.read"}}}
	effective, err := Intersect(context.Background(), idp, "usr_alice", []string{"agent.read", "agent.write"})
	if err != nil {
		t.Fatalf("intersect: %v", err)
	}
	if len(effective) != 1 || effective[0] != "agent.read" {
		t.Errorf("got %v want [agent.read]", effective)
	}
}

func TestIntersectRejectsAllRevoked(t *testing.T) {
	idp := &fakeIDP{current: map[string][]string{"usr_alice": {}}}
	_, err := Intersect(context.Background(), idp, "usr_alice", []string{"agent.read"})
	if !errors.Is(err, ErrFlagMismatch) {
		t.Errorf("got %v want ErrFlagMismatch", err)
	}
}

func TestIntersectEmptyClaimed(t *testing.T) {
	idp := &fakeIDP{current: map[string][]string{"usr_alice": {"x"}}}
	got, err := Intersect(context.Background(), idp, "usr_alice", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("got %v want []", got)
	}
}

func TestIntersectPrincipalNotFound(t *testing.T) {
	idp := &fakeIDP{current: map[string][]string{}}
	_, err := Intersect(context.Background(), idp, "missing", []string{"x"})
	if err == nil {
		t.Fatal("expected error for unknown principal")
	}
}
