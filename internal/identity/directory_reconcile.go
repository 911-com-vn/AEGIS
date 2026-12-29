package identity

import (
	"strings"
)

// DF-23: Pure, immutable IM directory reconciliation planner (inspired by Dify
// core/human_input_v2/im_integration/sync_reconciliation.py). Zero DB/network I/O.

type ReconciliationBlockCode string

const (
	BlockDuplicateProviderUserID ReconciliationBlockCode = "duplicate_provider_user_id"
	BlockDuplicateCurrentID      ReconciliationBlockCode = "duplicate_current_identity"
	BlockAmbiguousContactEmail   ReconciliationBlockCode = "ambiguous_contact_email"
	BlockAmbiguousProviderEmail  ReconciliationBlockCode = "ambiguous_provider_email"
)

type ReconciliationReasonCode string

const (
	ReasonProviderIDMatch ReconciliationReasonCode = "provider_user_id_match"
	ReasonEmailMatch      ReconciliationReasonCode = "normalized_email_match"
	ReasonMissingEmail    ReconciliationReasonCode = "missing_email"
	ReasonNoContactMatch  ReconciliationReasonCode = "no_contact_match"
	ReasonAbsentFromDir   ReconciliationReasonCode = "identity_absent_from_directory"
)

type DirectoryEntry struct {
	ProviderUserID string
	DisplayName    string
	Email          string
}

type CurrentIdentity struct {
	IdentityID     string
	ProviderUserID string
	DisplayName    string
	Email          string
}

type ContactRecord struct {
	ContactID string
	Email     string
}

type ReconciliationAction struct {
	Op             string // create | update | bind | remove | skip
	ProviderUserID string
	IdentityID     string
	ContactID      string
	Reason         ReconciliationReasonCode
}

type ReconciliationPlan struct {
	Blocked []ReconciliationBlockCode
	Actions []ReconciliationAction
}

func normalizeEmail(e string) string { return strings.ToLower(strings.TrimSpace(e)) }

// PlanDirectorySync computes a deterministic, side-effect-free reconciliation plan.
func PlanDirectorySync(entries []DirectoryEntry, current []CurrentIdentity, contacts []ContactRecord) ReconciliationPlan {
	var plan ReconciliationPlan

	// 1. Detect whole-plan blocking invariants.
	seenDirID := map[string]int{}
	seenDirEmail := map[string]int{}
	for _, e := range entries {
		seenDirID[e.ProviderUserID]++
		if em := normalizeEmail(e.Email); em != "" {
			seenDirEmail[em]++
		}
	}
	for _, cnt := range seenDirID {
		if cnt > 1 {
			plan.Blocked = append(plan.Blocked, BlockDuplicateProviderUserID)
			break
		}
	}
	for _, cnt := range seenDirEmail {
		if cnt > 1 {
			plan.Blocked = append(plan.Blocked, BlockAmbiguousProviderEmail)
			break
		}
	}

	seenCurID := map[string]int{}
	curByProv := map[string]CurrentIdentity{}
	for _, c := range current {
		seenCurID[c.ProviderUserID]++
		curByProv[c.ProviderUserID] = c
	}
	for _, cnt := range seenCurID {
		if cnt > 1 {
			plan.Blocked = append(plan.Blocked, BlockDuplicateCurrentID)
			break
		}
	}

	contactsByEmail := map[string][]ContactRecord{}
	for _, c := range contacts {
		if em := normalizeEmail(c.Email); em != "" {
			contactsByEmail[em] = append(contactsByEmail[em], c)
		}
	}
	for _, list := range contactsByEmail {
		if len(list) > 1 {
			plan.Blocked = append(plan.Blocked, BlockAmbiguousContactEmail)
			break
		}
	}

	if len(plan.Blocked) > 0 {
		return plan
	}

	// 2. Plan creates, updates, and bindings.
	presentProv := map[string]bool{}
	for _, e := range entries {
		presentProv[e.ProviderUserID] = true
		em := normalizeEmail(e.Email)
		if cur, ok := curByProv[e.ProviderUserID]; ok {
			if cur.DisplayName != e.DisplayName || normalizeEmail(cur.Email) != em {
				plan.Actions = append(plan.Actions, ReconciliationAction{
					Op:             "update",
					ProviderUserID: e.ProviderUserID,
					IdentityID:     cur.IdentityID,
					Reason:         ReasonProviderIDMatch,
				})
			}
			continue
		}
		if em == "" {
			plan.Actions = append(plan.Actions, ReconciliationAction{
				Op:             "skip",
				ProviderUserID: e.ProviderUserID,
				Reason:         ReasonMissingEmail,
			})
			continue
		}
		matches := contactsByEmail[em]
		if len(matches) == 1 {
			plan.Actions = append(plan.Actions, ReconciliationAction{
				Op:             "create",
				ProviderUserID: e.ProviderUserID,
				ContactID:      matches[0].ContactID,
				Reason:         ReasonEmailMatch,
			})
		} else {
			plan.Actions = append(plan.Actions, ReconciliationAction{
				Op:             "skip",
				ProviderUserID: e.ProviderUserID,
				Reason:         ReasonNoContactMatch,
			})
		}
	}

	// 3. Plan removals for identities absent from the directory.
	for _, c := range current {
		if !presentProv[c.ProviderUserID] {
			plan.Actions = append(plan.Actions, ReconciliationAction{
				Op:             "remove",
				ProviderUserID: c.ProviderUserID,
				IdentityID:     c.IdentityID,
				Reason:         ReasonAbsentFromDir,
			})
		}
	}
	return plan
}
