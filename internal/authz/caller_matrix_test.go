package authz

import (
	"errors"
	"testing"
)

func TestValidateRouteMatrixFailClosedOnUndeclaredRoute(t *testing.T) {
	declared := DeclaredRouteScopes()
	registered := make([]RouteKey, 0, len(declared))
	for _, d := range declared {
		registered = append(registered, RouteKey{Method: d.Method, Path: d.Path})
	}
	if err := ValidateRouteMatrix(registered, declared); err != nil {
		t.Fatalf("declared routes should validate cleanly, got %v", err)
	}

	// Adding an undeclared route must fail closed.
	withLeak := append(registered, RouteKey{Method: "POST", Path: "/api/v1/shadow-admin"})
	if err := ValidateRouteMatrix(withLeak, declared); !errors.Is(err, ErrRouteUndeclared) {
		t.Fatalf("expected ErrRouteUndeclared, got %v", err)
	}
}

func TestCheckCallerScopeEnforcesPrincipalKindAndScope(t *testing.T) {
	approveSpec := RouteScopeSpec{
		Method:            "POST",
		Path:              "/api/v1/approvals/:id/decide",
		RequiredScope:     "approval.decide",
		AllowedPrincipals: []PrincipalKind{PrincipalHuman},
	}

	// Human with approval.decide -> allowed.
	if err := CheckCallerScope(approveSpec, PrincipalHuman, []string{"approval.read", "approval.decide"}); err != nil {
		t.Fatalf("human with scope should pass, got %v", err)
	}

	// ServiceAccount even with approval.decide -> denied (Human-only route).
	if err := CheckCallerScope(approveSpec, PrincipalServiceAccount, []string{"approval.decide"}); !errors.Is(err, ErrCallerKindDenied) {
		t.Fatalf("expected ErrCallerKindDenied for ServiceAccount, got %v", err)
	}

	// Human without approval.decide -> denied.
	if err := CheckCallerScope(approveSpec, PrincipalHuman, []string{"approval.read"}); !errors.Is(err, ErrScopeDenied) {
		t.Fatalf("expected ErrScopeDenied for missing scope, got %v", err)
	}
}
