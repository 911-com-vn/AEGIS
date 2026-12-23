package selfimprove

import (
	"testing"

	"github.com/aegis/aegis/internal/auth"
)

func TestReviewerPoolsFourTypes(t *testing.T) {
	members := []Reviewer{
		{ID: "usr_owner", Email: "owner@example.com", Role: "owner", Active: true},
		{ID: "usr_admin", Email: "admin@example.com", Role: "admin", Active: true},
		{ID: "usr_member", Email: "member@example.com", Role: "member", Active: true},
		{ID: "usr_invited", Email: "invited@example.com", Role: "member", Active: true},
		{ID: "usr_inactive", Email: "gone@example.com", Role: "admin", Active: false},
	}
	if got := PoolFor(members, ReviewerAdmins, nil); len(got) != 2 {
		t.Fatalf("admins pool = %+v", got)
	}
	if got := PoolFor(members, ReviewerTeam, nil); len(got) != 4 {
		t.Fatalf("team pool = %+v", got)
	}
	if got := PoolFor(members, ReviewerCustom, []string{"invited@example.com"}); len(got) != 1 || got[0].ID != "usr_invited" {
		t.Fatalf("custom pool = %+v", got)
	}
	if got := PoolFor(members, ReviewerNone, nil); len(got) != 0 {
		t.Fatalf("none pool = %+v", got)
	}
	selected, err := SelectReviewer(PoolFor(members, ReviewerAdmins, nil), 0)
	if err != nil || selected.ID != "usr_admin" {
		t.Fatalf("seeded selection = %+v err=%v", selected, err)
	}
}

func TestIsEligibleDecider(t *testing.T) {
	members := []Reviewer{
		{ID: "usr_owner", Email: "owner@example.com", Role: "owner", Active: true},
		{ID: "usr_invited", Email: "invited@example.com", Role: "member", Active: true},
	}
	admin := auth.Principal{ID: "usr_owner", Kind: auth.KindHuman, Email: "owner@example.com"}
	member := auth.Principal{ID: "usr_member", Kind: auth.KindHuman, Email: "member@example.com"}
	invited := auth.Principal{ID: "usr_invited", Kind: auth.KindHuman, Email: "invited@example.com"}
	agent := auth.Principal{ID: "agt_bot", Kind: auth.KindAgent}
	if !IsEligibleDecider(admin, ReviewerAdmins, nil, members) || IsEligibleDecider(member, ReviewerAdmins, nil, members) {
		t.Fatal("admins guard wrong")
	}
	if !IsEligibleDecider(invited, ReviewerCustom, []string{"invited@example.com"}, members) {
		t.Fatal("custom guard wrong")
	}
	if !IsEligibleDecider(admin, ReviewerNone, nil, members) || IsEligibleDecider(invited, ReviewerNone, nil, members) {
		t.Fatal("none guard wrong")
	}
	if IsEligibleDecider(agent, ReviewerTeam, nil, members) {
		t.Fatal("agent must never be an eligible decider")
	}
}
