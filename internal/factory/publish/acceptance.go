package publish

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

// Why the policy of a factory leaves a proposal to a person.
const (
	WaitPolicyOff  = "policy_off"
	WaitExpired    = "policy_expired"
	WaitUsedUp     = "policy_used_up"
	WaitMaxOpen    = "max_open"
	WaitSource     = "source"
	WaitPath       = "path"
	WaitRisk       = "risk"
	defaultMaxOpen = 5
)

var risks = []string{"low", "medium", "high"}

// Acceptance is the policy by which a factory accepts work that it found by
// itself. The zero value accepts nothing.
type Acceptance struct {
	Auto      bool       `json:"auto"`
	Sources   []string   `json:"sources"`   // names of automations; empty is all
	Paths     []string   `json:"paths"`     // globs that every named file has to match; empty is all
	MaxRisk   string     `json:"max_risk"`  // low, medium or high
	MaxOpen   int        `json:"max_open"`  // accepted items that are not finished; 0 is no limit
	MaxTotal  int        `json:"max_total"` // acceptances since the policy was saved; 0 is no limit
	ExpiresAt *time.Time `json:"expires_at"`

	// These are only read.
	Accepted  int        `json:"accepted"`
	UpdatedBy string     `json:"updated_by"`
	UpdatedAt *time.Time `json:"updated_at"`
}

// UnmarshalJSON gives a limit that is not named its default instead of none.
func (a *Acceptance) UnmarshalJSON(raw []byte) error {
	type plain Acceptance
	v := plain{MaxRisk: "low", MaxOpen: defaultMaxOpen}
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	*a = Acceptance(v)
	return nil
}

// Check cleans what a person entered, or says what is wrong with it.
func (a *Acceptance) Check(now time.Time) error {
	for _, list := range []*[]string{&a.Sources, &a.Paths} {
		clean := []string{}
		for _, s := range *list {
			if s = strings.TrimSpace(s); s != "" && !slices.Contains(clean, s) {
				clean = append(clean, s)
			}
			if len(s) > 200 || len(clean) > 100 {
				return errors.New("list_too_long")
			}
		}
		*list = clean
	}
	for _, p := range a.Paths {
		if globToRegexp(p) == nil {
			return errors.New("invalid_path_pattern")
		}
	}
	switch {
	case !slices.Contains(risks, a.MaxRisk):
		return errors.New("invalid_max_risk")
	case a.MaxOpen < 0 || a.MaxOpen > 1000 || a.MaxTotal < 0 || a.MaxTotal > 100_000:
		return errors.New("out_of_range")
	case a.Auto && a.ExpiresAt != nil && !a.ExpiresAt.After(now):
		return errors.New("already_expired")
	}
	return nil
}

// WaitsFor says why the policy does not accept such work, or returns "". open
// counts the accepted items that are not finished.
func (a Acceptance) WaitsFor(source string, files []string, risk string, open int, now time.Time) string {
	switch {
	case !a.Auto:
		return WaitPolicyOff
	case a.ExpiresAt != nil && !a.ExpiresAt.After(now):
		return WaitExpired
	case a.MaxTotal > 0 && a.Accepted >= a.MaxTotal:
		return WaitUsedUp
	case len(a.Sources) > 0 && !slices.Contains(a.Sources, source):
		return WaitSource
	case !slices.Contains(risks, risk) || slices.Index(risks, risk) > slices.Index(risks, a.MaxRisk):
		return WaitRisk
	}
	if len(a.Paths) > 0 {
		for _, f := range files {
			if !safePath(f) || !slices.ContainsFunc(a.Paths, func(p string) bool { re := globToRegexp(p); return re != nil && re.MatchString(f) }) {
				return WaitPath
			}
		}
	}
	if a.MaxOpen > 0 && open >= a.MaxOpen {
		return WaitMaxOpen
	}
	return ""
}
