package selfimprove

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"strings"

	"github.com/aegis/aegis/internal/auth"
)

var ErrReviewerNotEligible = errors.New("reviewer_not_eligible")

// PoolFor filters a workspace member directory by reviewerType (§4.5).
func PoolFor(members []Reviewer, reviewerType string, emails []string) []Reviewer {
	allowedEmails := map[string]bool{}
	for _, e := range emails {
		allowedEmails[strings.ToLower(strings.TrimSpace(e))] = true
	}
	out := []Reviewer{}
	for _, m := range members {
		if !m.Active {
			continue
		}
		switch reviewerType {
		case ReviewerAdmins:
			if m.Role != "owner" && m.Role != "admin" {
				continue
			}
		case ReviewerTeam:
			// all active members
		case ReviewerCustom:
			if !allowedEmails[strings.ToLower(strings.TrimSpace(m.Email))] {
				continue
			}
		case ReviewerNone:
			return []Reviewer{}
		default:
			return []Reviewer{}
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// SelectReviewer picks one reviewer uniformly at random using crypto/rand.
// When seed >= 0 (tests), selection is deterministic.
func SelectReviewer(pool []Reviewer, seed int64) (Reviewer, error) {
	if len(pool) == 0 {
		return Reviewer{}, errors.New("reviewer_pool_empty")
	}
	idx := 0
	if seed >= 0 {
		idx = int(seed % int64(len(pool)))
		if idx < 0 {
			idx += len(pool)
		}
	} else {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(pool))))
		if err != nil {
			return Reviewer{}, fmt.Errorf("reviewer selection: %w", err)
		}
		idx = int(n.Int64())
	}
	return pool[idx], nil
}

// ReviewerSeedFromRand supplies an optional deterministic seed for tests.
func ReviewerSeedFromRand(seedBytes [8]byte) int64 {
	return int64(binary.BigEndian.Uint64(seedBytes[:]))
}

// IsEligibleDecider enforces the F20 reviewer pool guard BEFORE the F5
// AuthorizeDecision call. For reviewerType=none the console decision right
// belongs to workspace admins (§4.5). Agents are always rejected.
func IsEligibleDecider(p auth.Principal, reviewerType string, emails []string, pool []Reviewer) bool {
	if p.ID == "" || p.Kind == auth.KindAgent {
		return false
	}
	if reviewerType == ReviewerNone {
		for _, m := range pool {
			if m.Active && m.ID == p.ID && (m.Role == "owner" || m.Role == "admin") {
				return true
			}
		}
		return false
	}
	for _, m := range PoolFor(pool, reviewerType, emails) {
		if m.ID == p.ID || (m.Email != "" && strings.EqualFold(m.Email, p.Email)) {
			return true
		}
	}
	return false
}
