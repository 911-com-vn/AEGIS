package main

import "testing"

func TestStartingRepo(t *testing.T) {
	repo, commit := startingRepo([]any{"github.com:acme/app@abc1234"})
	if repo != "acme/app" || commit != "abc1234" {
		t.Fatalf("got %q %q", repo, commit)
	}
	for _, refs := range [][]any{nil, {}, {42}, {"acme/app"}} {
		if repo, _ := startingRepo(refs); repo != "" {
			t.Fatalf("%v: got %q", refs, repo)
		}
	}
}
