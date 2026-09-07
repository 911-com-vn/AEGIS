package gateway

import (
	"context"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/auth"
)

func TestMockAuthRoundTrip(t *testing.T) {
	key := []byte("test-secret-key-32-bytes-long!!")
	mock := auth.NewMockProvider(key, "test-issuer", "test-audience")

	p := auth.Principal{
		ID:          "usr_mock",
		Kind:        auth.KindHuman,
		Email:       "mock@example.com",
		DisplayName: "Mock User",
		Workspaces:  []string{"ws_test"},
	}
	tok, err := mock.Issue(p)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if tok == "" {
		t.Fatal("Issue: empty token")
	}

	got, err := mock.Verify(context.Background(), tok)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if got.ID != p.ID {
		t.Errorf("ID: got %s want %s", got.ID, p.ID)
	}
	if got.Kind != p.Kind {
		t.Errorf("Kind: got %v want %v", got.Kind, p.Kind)
	}
	if got.Email != p.Email {
		t.Errorf("Email: got %s", got.Email)
	}
	if !got.HasWorkspaceAccess("ws_test") {
		t.Error("expected workspace access")
	}
}

func TestMockAuthRejectsTamperedToken(t *testing.T) {
	key := []byte("test-secret-key-32-bytes-long!!")
	mock := auth.NewMockProvider(key, "test-issuer", "test-audience")
	p := auth.Principal{ID: "usr_t", Kind: auth.KindHuman}
	tok, _ := mock.Issue(p)
	tampered := tok[:len(tok)-1] + "X" // flip last char
	_, err := mock.Verify(context.Background(), tampered)
	if err == nil {
		t.Error("expected error for tampered token")
	}
}

func TestMockAuthRejectsExpiredToken(t *testing.T) {
	key := []byte("test-secret-key-32-bytes-long!!")
	mock := auth.NewMockProvider(key, "test-issuer", "test-audience")
	// Inject a token with ExpiresAt in the past.
	p := auth.Principal{ID: "usr_exp", Kind: auth.KindHuman, ExpiresAt: time.Now().Add(-1 * time.Hour)}
	tok, _ := mock.Issue(p)
	_, err := mock.Verify(context.Background(), tok)
	if err == nil {
		t.Error("expected error for expired token")
	}
}

func TestMockAuthRejectsWrongIssuer(t *testing.T) {
	key := []byte("test-secret-key-32-bytes-long!!")
	issuerA := auth.NewMockProvider(key, "issuer-A", "aud")
	issuerB := auth.NewMockProvider(key, "issuer-B", "aud")
	p := auth.Principal{ID: "usr_x", Kind: auth.KindHuman}
	tok, _ := issuerA.Issue(p)
	_, err := issuerB.Verify(context.Background(), tok)
	if err == nil {
		t.Error("expected wrong-issuer error")
	}
}
