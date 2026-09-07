package gateway

import (
	"context"
	"errors"
	"testing"

	"github.com/aegis/aegis/internal/auth"
)

func TestPrincipalString(t *testing.T) {
	p := auth.Principal{
		ID:          "usr_test",
		Kind:        auth.KindHuman,
		Email:       "test@example.com",
		DisplayName: "Test User",
		Workspaces:  []string{"ws_test"},
	}
	if p.ID != "usr_test" {
		t.Errorf("ID: got %s", p.ID)
	}
	if p.Kind != auth.KindHuman {
		t.Errorf("Kind: got %v want %v", p.Kind, auth.KindHuman)
	}
}

func TestPrincipalKindConstants(t *testing.T) {
	if auth.KindHuman != "human" {
		t.Errorf("KindHuman: got %v", auth.KindHuman)
	}
	if auth.KindAgent != "agent" {
		t.Errorf("KindAgent: got %v", auth.KindAgent)
	}
}

type fakeProvider struct {
	principal auth.Principal
	err       error
}

func (f *fakeProvider) Verify(ctx context.Context, rawToken string) (auth.Principal, error) {
	return f.principal, f.err
}

func TestIdentityProviderInterface(t *testing.T) {
	var _ auth.IdentityProvider = (*fakeProvider)(nil)
	p, err := (&fakeProvider{
		principal: auth.Principal{ID: "usr_fake", Kind: auth.KindHuman},
		err:       nil,
	}).Verify(context.Background(), "any-token")
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if p.ID != "usr_fake" {
		t.Errorf("ID: got %s", p.ID)
	}
}

func TestIdentityProviderError(t *testing.T) {
	_, err := (&fakeProvider{err: errors.New("token expired")}).Verify(context.Background(), "any-token")
	if err == nil {
		t.Error("expected error")
	}
}
