package capability

import "fmt"

// AttenuateStrings returns the child's list after verifying it is a
// subset of the parent's. An empty child list inherits the parent's.
// Any element absent from the parent is a hard error — without this, a
// child could mint itself a role the parent never held, which is
// privilege escalation straight through the D0 intersection.
//
// F12 D3: used to attenuate Roles and Tags when minting a derived
// capability token, mirroring how Scope is attenuated in F6.
func AttenuateStrings(parent, child []string) ([]string, error) {
	if len(child) == 0 {
		// Empty child inherits the parent's full list.
		out := make([]string, len(parent))
		copy(out, parent)
		return out, nil
	}
	parentSet := make(map[string]struct{}, len(parent))
	for _, p := range parent {
		parentSet[p] = struct{}{}
	}
	out := make([]string, 0, len(child))
	for _, c := range child {
		if _, ok := parentSet[c]; !ok {
			return nil, fmt.Errorf("capability: %q not present on parent", c)
		}
		out = append(out, c)
	}
	return out, nil
}
