
package auth

import (
	"testing"
	"time"
)

func TestPrincipalFromClaims(t *testing.T) {
	c := keycloakClaims{
		Email:             "ops@aegis.test",
		PreferredUsername: "ops",
		Groups:            []string{"dpt_default"},
		Workspaces:        []string{"ws_e2e"},
		Flags:             []string{"agent.admin.console"},
	}
	p := principalFromClaims("87dd0637-f7df-4b0b-9617-57760f2d1107", c, time.Now().Add(time.Hour))

	if p.ID != "usr_87dd0637f7df4b0b961757760f2d1107" {
		t.Fatalf("ID normalization wrong: %q", p.ID)
	}
	if err := p.Validate(); err != nil {
		t.Fatalf("Validate failed for normalized ID: %v", err)
	}
	if p.Kind != KindHuman {
		t.Fatalf("kind = %v, want human", p.Kind)
	}
	if len(p.Workspaces) != 1 || p.Workspaces[0] != "ws_e2e" {
		t.Fatalf("workspaces wrong: %v", p.Workspaces)
	}
	if len(p.Flags) != 1 || p.Flags[0] != "agent.admin.console" {
		t.Fatalf("flags wrong: %v", p.Flags)
	}
	if p.DisplayName != "ops" {
		t.Fatalf("display name wrong: %q", p.DisplayName)
	}
}
