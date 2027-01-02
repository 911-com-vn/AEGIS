package authz

import (
	"errors"
	"fmt"
	"strings"
)

// PrincipalKind enumerates the caller categories enforced by the compile-time
// L17 CallerScope Matrix (M3.5 / 911-683).
type PrincipalKind string

const (
	PrincipalHuman          PrincipalKind = "Human"
	PrincipalServiceAccount PrincipalKind = "ServiceAccount"
	PrincipalNode           PrincipalKind = "Node"
)

// RouteKey uniquely identifies an HTTP method + normalized route path.
type RouteKey struct {
	Method string
	Path   string
}

// RouteScopeSpec declares the mandatory capability scope and allowed principal
// kinds for a registered AEGIS API route.
type RouteScopeSpec struct {
	Method            string
	Path              string
	RequiredScope     string
	AllowedPrincipals []PrincipalKind
}

var (
	// ErrRouteUndeclared is returned during CI/boot matrix validation when a
	// registered route lacks a declared CallerScope entry (fail-closed L17).
	ErrRouteUndeclared = errors.New("authz: route missing from declared CallerScope matrix")

	// ErrCallerKindDenied is returned (HTTP 403) when a principal kind is not
	// permitted to invoke the route.
	ErrCallerKindDenied = errors.New("authz: principal kind not permitted for route")

	// ErrScopeDenied is returned (HTTP 403) when a principal lacks the route's
	// RequiredScope.
	ErrScopeDenied = errors.New("authz: principal lacks required capability scope")
)

// DeclaredRouteScopes returns the canonical L17 CallerScope matrix for core
// factory, work-item, approval, run, incident, and node routes.
func DeclaredRouteScopes() []RouteScopeSpec {
	return []RouteScopeSpec{
		{Method: "GET", Path: "/api/v1/factories", RequiredScope: "factory.read", AllowedPrincipals: []PrincipalKind{PrincipalHuman, PrincipalServiceAccount}},
		{Method: "POST", Path: "/api/v1/factories/:id/work-items", RequiredScope: "work_item.write", AllowedPrincipals: []PrincipalKind{PrincipalHuman, PrincipalServiceAccount}},
		{Method: "GET", Path: "/api/v1/work-items/:id", RequiredScope: "work_item.read", AllowedPrincipals: []PrincipalKind{PrincipalHuman, PrincipalServiceAccount}},
		{Method: "POST", Path: "/api/v1/work-items/:id/cancel", RequiredScope: "work_item.write", AllowedPrincipals: []PrincipalKind{PrincipalHuman, PrincipalServiceAccount}},
		{Method: "GET", Path: "/api/v1/approvals", RequiredScope: "approval.read", AllowedPrincipals: []PrincipalKind{PrincipalHuman, PrincipalServiceAccount}},
		{Method: "POST", Path: "/api/v1/approvals/:id/decide", RequiredScope: "approval.decide", AllowedPrincipals: []PrincipalKind{PrincipalHuman}},
		{Method: "POST", Path: "/api/v1/runs", RequiredScope: "run.write", AllowedPrincipals: []PrincipalKind{PrincipalHuman, PrincipalServiceAccount}},
		{Method: "GET", Path: "/api/v1/runs/:id", RequiredScope: "run.read", AllowedPrincipals: []PrincipalKind{PrincipalHuman, PrincipalServiceAccount, PrincipalNode}},
		{Method: "GET", Path: "/api/v1/incidents", RequiredScope: "incident.read", AllowedPrincipals: []PrincipalKind{PrincipalHuman, PrincipalServiceAccount}},
		{Method: "POST", Path: "/api/v1/incidents/:id/ack", RequiredScope: "incident.write", AllowedPrincipals: []PrincipalKind{PrincipalHuman, PrincipalServiceAccount}},
		{Method: "POST", Path: "/api/v1/incidents/:id/resolve", RequiredScope: "incident.write", AllowedPrincipals: []PrincipalKind{PrincipalHuman, PrincipalServiceAccount}},
		{Method: "GET", Path: "/api/v1/nodes", RequiredScope: "node.read", AllowedPrincipals: []PrincipalKind{PrincipalHuman, PrincipalServiceAccount}},
		{Method: "POST", Path: "/api/v1/nodes/heartbeat", RequiredScope: "node.heartbeat", AllowedPrincipals: []PrincipalKind{PrincipalNode}},
	}
}

func normalizeRouteKey(method, path string) RouteKey {
	return RouteKey{
		Method: strings.ToUpper(strings.TrimSpace(method)),
		Path:   strings.TrimSpace(path),
	}
}

// ValidateRouteMatrix enforces 100% coverage between registered routes and
// declared RouteScopeSpecs (fail-closed L17 CI gate).
func ValidateRouteMatrix(registered []RouteKey, declared []RouteScopeSpec) error {
	idx := make(map[RouteKey]RouteScopeSpec, len(declared))
	for _, spec := range declared {
		k := normalizeRouteKey(spec.Method, spec.Path)
		if k.Method == "" || k.Path == "" || strings.TrimSpace(spec.RequiredScope) == "" || len(spec.AllowedPrincipals) == 0 {
			return fmt.Errorf("%w: invalid spec for %s %s", ErrRouteUndeclared, spec.Method, spec.Path)
		}
		idx[k] = spec
	}
	var missing []string
	for _, r := range registered {
		k := normalizeRouteKey(r.Method, r.Path)
		if _, ok := idx[k]; !ok {
			missing = append(missing, k.Method+" "+k.Path)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: %s", ErrRouteUndeclared, strings.Join(missing, ", "))
	}
	return nil
}

// CheckCallerScope enforces that the caller's PrincipalKind and granted scopes
// satisfy spec (fail-closed on missing scope or disallowed principal kind).
func CheckCallerScope(spec RouteScopeSpec, kind PrincipalKind, grantedScopes []string) error {
	kindAllowed := false
	for _, allowed := range spec.AllowedPrincipals {
		if allowed == kind {
			kindAllowed = true
			break
		}
	}
	if !kindAllowed {
		return fmt.Errorf("%w: %s cannot call %s %s", ErrCallerKindDenied, kind, spec.Method, spec.Path)
	}
	req := strings.TrimSpace(spec.RequiredScope)
	if req == "" {
		return fmt.Errorf("%w: empty required scope", ErrScopeDenied)
	}
	for _, g := range grantedScopes {
		if strings.TrimSpace(g) == req || strings.TrimSpace(g) == "*" {
			return nil
		}
	}
	return fmt.Errorf("%w: missing %q for %s %s", ErrScopeDenied, req, spec.Method, spec.Path)
}
