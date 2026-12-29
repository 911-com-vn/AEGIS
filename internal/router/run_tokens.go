package router

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/serviceaccount"
)

const (
	runTokenPrefix = "art_"
	// runTokenMaxAge covers runs whose end was never reported.
	runTokenMaxAge = 24 * time.Hour
)

var errRunToken = errors.New("invalid run token")

// RunTokens issues and checks the tokens that tell the gateway which run an
// agent is in. A token is only the run's ID and a signature: workspace, parent
// and starter are read from the run store on every call, and the token stops
// working when the run ends.
type RunTokens struct {
	key  []byte
	runs cluster.RunStore
	// Accounts looks up a service account and why it is blocked. Without it a run
	// that a service account started gets no token.
	Accounts func(ctx context.Context, id string) (who auth.Principal, blocked string, err error)
}

// NewRunTokens builds the issuer. Gateways that share a run store must share key.
func NewRunTokens(key []byte, runs cluster.RunStore) *RunTokens {
	return &RunTokens{key: key, runs: runs}
}

func (t *RunTokens) sign(runID string) string {
	m := hmac.New(sha256.New, t.key)
	m.Write([]byte("aegis-run-token:" + runID))
	return hex.EncodeToString(m.Sum(nil))
}

// Issue returns the token of a run, or an error if the run could not use it.
func (t *RunTokens) Issue(runID string) (string, error) {
	if _, err := t.principal(runID); err != nil {
		return "", err
	}
	return runTokenPrefix + runID + "." + t.sign(runID), nil
}

// principal is who the agent inside a run acts as.
//
// An agent that starts a run lends it its own identity, so its delegations and
// approval rules keep applying. For a run a human started the agent gets an
// identity of its own: requests must not appear to come from the human, who
// may be the one to approve them.
func (t *RunTokens) principal(runID string) (auth.Principal, error) {
	line, ok := cluster.Lineage(t.runs, runID)
	if !ok {
		return auth.Principal{}, errRunToken
	}
	rec, root := line[0], line[len(line)-1]
	if !cluster.Stoppable(rec.Status) || time.Since(rec.CreatedAt) > runTokenMaxAge ||
		rec.WorkspaceID == "" || rec.StartedBy == "" || root.StartedBy == "" {
		return auth.Principal{}, errRunToken
	}
	id := rec.StartedBy
	if !strings.HasPrefix(id, "agt_") {
		id = "agt_" + strings.ToLower(rec.RunID)
	}
	if IsPrincipalSuspended(id) || IsPrincipalSuspended(root.StartedBy) {
		return auth.Principal{}, errRunToken
	}
	p := auth.Principal{ID: id, Kind: auth.KindAgent, Workspaces: []string{rec.WorkspaceID},
		RunID: rec.RunID, InitiatedBy: root.StartedBy}
	if serviceaccount.IsID(root.StartedBy) {
		// The agent has the rights of the account, and loses them with it.
		if t.Accounts == nil {
			return auth.Principal{}, errRunToken
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		acc, blocked, err := t.Accounts(ctx, root.StartedBy)
		if err != nil || blocked != "" || !acc.HasWorkspaceAccess(rec.WorkspaceID) {
			return auth.Principal{}, errRunToken
		}
		p.Flags, p.ServiceAccountID, p.FactoryID = acc.Flags, acc.ServiceAccountID, acc.FactoryID
	}
	return p, nil
}

// Provider accepts run tokens besides next's own. Use it only on the MCP
// routes: nothing else is meant for an agent inside a run. A nil t is next.
func (t *RunTokens) Provider(next auth.IdentityProvider) auth.IdentityProvider {
	if t == nil {
		return next
	}
	return runTokenProvider{tokens: t, next: next}
}

type runTokenProvider struct {
	tokens *RunTokens
	next   auth.IdentityProvider
}

func (p runTokenProvider) Verify(ctx context.Context, raw string) (auth.Principal, error) {
	rest, ok := strings.CutPrefix(raw, runTokenPrefix)
	if !ok {
		return p.next.Verify(ctx, raw)
	}
	runID, sig, _ := strings.Cut(rest, ".")
	if !hmac.Equal([]byte(sig), []byte(p.tokens.sign(runID))) {
		return auth.Principal{}, errRunToken
	}
	return p.tokens.principal(runID)
}
