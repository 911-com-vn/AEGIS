package capability

import (
	"errors"
	"testing"

	"github.com/aegis/aegis/internal/authz"
)

func TestAttenuateStrings(t *testing.T) {
	parent := []string{"data-engineer", "reporting"}
	cases := []struct {
		name  string
		child []string
		want  []string
		err   bool
	}{
		{"subset ok", []string{"reporting"}, []string{"reporting"}, false},
		{"empty inherits", nil, []string{"data-engineer", "reporting"}, false},
		{"superset error", []string{"data-engineer", "admin"}, nil, true},
		{"foreign element error", []string{"admin"}, nil, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := AttenuateStrings(parent, tc.child)
			if tc.err {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("got %v, want %v", got, tc.want)
				}
			}
		})
	}
}

func TestRequireRoleTag(t *testing.T) {
	roles := []string{"data-engineer"}
	tags := []string{"reporting"}
	if err := authz.RequireRoleTag(roles, tags, []string{"data-engineer"}, []string{"reporting"}); err != nil {
		t.Fatalf("expected pass, got %v", err)
	}
	if err := authz.RequireRoleTag(roles, tags, []string{"admin"}, nil); !errors.Is(err, authz.ErrRoleTagMissing) {
		t.Fatalf("expected ErrRoleTagMissing for missing role, got %v", err)
	}
	if err := authz.RequireRoleTag(roles, tags, nil, []string{"etl"}); !errors.Is(err, authz.ErrRoleTagMissing) {
		t.Fatalf("expected ErrRoleTagMissing for missing tag, got %v", err)
	}
	if err := authz.RequireRoleTag(roles, tags, nil, nil); err != nil {
		t.Fatalf("empty required should pass, got %v", err)
	}
}
