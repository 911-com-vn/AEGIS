package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path"
	"strings"
	"testing/fstest"
	"time"

	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/factory/artifact"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/eval"
	"github.com/aegis/aegis/internal/factory/integration"
	ghclient "github.com/aegis/aegis/internal/factory/integration/github"
	"github.com/aegis/aegis/internal/factory/selfimprove"
	"github.com/aegis/aegis/internal/router"
	"github.com/jackc/pgx/v5/pgxpool"
)

// pgPRUpserter persists F20 kind=pr_link artifacts into factory_pull_requests
// so F20 metrics and F19 merge attribution see every agent-opened PR.
type pgPRUpserter struct {
	pool *pgxpool.Pool
}

func (u *pgPRUpserter) UpsertPRLink(in artifact.PRLinkInput) {
	if u == nil || u.pool == nil || in.Repo == "" || in.Number <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var wsID, facID string
	if in.WorkItemID != "" {
		_ = u.pool.QueryRow(ctx, `SELECT workspace_id, factory_id FROM work_items WHERE id = $1`, in.WorkItemID).Scan(&wsID, &facID)
	}
	if wsID == "" && in.ImprovementID != "" {
		_ = u.pool.QueryRow(ctx, `SELECT workspace_id, factory_id FROM improvement_proposals WHERE id = $1`, in.ImprovementID).Scan(&wsID, &facID)
	}
	if wsID == "" {
		return
	}
	id := fmt.Sprintf("pr_%s_%d", strings.ReplaceAll(in.Repo, "/", "_"), in.Number)
	_, err := u.pool.Exec(ctx, `
		INSERT INTO factory_pull_requests
		    (id, workspace_id, factory_id, work_item_id, improvement_id, repo, number, url, title,
		     author_type, state, head_branch, head_sha, opened_at, updated_at)
		VALUES ($1, $2, NULLIF($3,''), NULLIF($4,''), NULLIF($5,''), $6, $7, $8, NULLIF($9,''),
		        'agent', 'open', NULLIF($10,''), NULLIF($11,''), now(), now())
		ON CONFLICT (repo, number) DO UPDATE SET
		    factory_id     = COALESCE(factory_pull_requests.factory_id, EXCLUDED.factory_id),
		    work_item_id   = COALESCE(factory_pull_requests.work_item_id, EXCLUDED.work_item_id),
		    improvement_id = COALESCE(factory_pull_requests.improvement_id, EXCLUDED.improvement_id),
		    url            = EXCLUDED.url,
		    title          = COALESCE(EXCLUDED.title, factory_pull_requests.title),
		    head_branch    = COALESCE(EXCLUDED.head_branch, factory_pull_requests.head_branch),
		    head_sha       = COALESCE(EXCLUDED.head_sha, factory_pull_requests.head_sha),
		    updated_at     = now()`,
		id, wsID, facID, in.WorkItemID, in.ImprovementID, in.Repo, in.Number, in.URL, in.Title, in.Branch, in.HeadSHA)
	if err != nil {
		log.Printf("gatewayd: F20 upsert pr_link %s#%d: %v", in.Repo, in.Number, err)
	}
}

// pgMergeLookup implements F19 MergeHandler Priority 1 (pr_link artifacts) and
// Priority 4 (work_items source_ref/result) with workspace/factory scoping.
type pgMergeLookup struct {
	pool *pgxpool.Pool
}

var (
	_ integration.ArtifactLookup       = (*pgMergeLookup)(nil)
	_ integration.ScopedArtifactLookup = (*pgMergeLookup)(nil)
	_ integration.WorkItemLookup       = (*pgMergeLookup)(nil)
	_ integration.ScopedWorkItemLookup = (*pgMergeLookup)(nil)
)

func (l *pgMergeLookup) FindPRLink(ctx context.Context, repo string, number int) (string, bool, error) {
	return l.FindPRLinkScoped(ctx, "", "", repo, number)
}

func (l *pgMergeLookup) FindPRLinkScoped(ctx context.Context, workspaceID, factoryID, repo string, number int) (string, bool, error) {
	if l == nil || l.pool == nil || repo == "" || number <= 0 {
		return "", false, nil
	}
	var b strings.Builder
	b.Grow(256)
	b.WriteString(`SELECT work_item_id FROM artifacts WHERE kind = 'pr_link' AND revoked_at IS NULL AND work_item_id IS NOT NULL`)
	args := make([]any, 0, 4)
	if workspaceID != "" {
		args = append(args, workspaceID)
		fmt.Fprintf(&b, ` AND workspace_id = $%d`, len(args))
	}
	if factoryID != "" {
		args = append(args, factoryID)
		fmt.Fprintf(&b, ` AND factory_id = $%d`, len(args))
	}
	args = append(args, repo, number)
	fmt.Fprintf(&b, ` AND meta->>'repo' = $%d AND (meta->>'number')::int = $%d ORDER BY created_at DESC LIMIT 1`, len(args)-1, len(args))
	var wiID string
	err := l.pool.QueryRow(ctx, b.String(), args...).Scan(&wiID)
	if err != nil || wiID == "" {
		return "", false, nil
	}
	return wiID, true, nil
}

func (l *pgMergeLookup) FindByGithubPR(ctx context.Context, repo string, number int, prURL string) ([]string, error) {
	return l.FindByGithubPRScoped(ctx, "", "", repo, number, prURL)
}

func (l *pgMergeLookup) FindByGithubPRScoped(ctx context.Context, workspaceID, factoryID, repo string, number int, prURL string) ([]string, error) {
	if l == nil || l.pool == nil {
		return nil, nil
	}
	var matchParts []string
	args := make([]any, 0, 5)
	var scopeParts []string
	if workspaceID != "" {
		args = append(args, workspaceID)
		scopeParts = append(scopeParts, fmt.Sprintf(`workspace_id = $%d`, len(args)))
	}
	if factoryID != "" {
		args = append(args, factoryID)
		scopeParts = append(scopeParts, fmt.Sprintf(`factory_id = $%d`, len(args)))
	}
	if prURL != "" {
		args = append(args, prURL)
		p := len(args)
		matchParts = append(matchParts, fmt.Sprintf(`(result->>'pr_url' = $%d OR source_ref->>'pr_url' = $%d)`, p, p))
	}
	if repo != "" && number > 0 {
		args = append(args, repo, number)
		matchParts = append(matchParts, fmt.Sprintf(`(source_ref->>'repo' = $%d AND COALESCE(NULLIF(source_ref->>'number',''),'0')::int = $%d)`, len(args)-1, len(args)))
	}
	if len(matchParts) == 0 {
		return nil, nil
	}
	scopeParts = append(scopeParts, "("+strings.Join(matchParts, " OR ")+")")
	query := `SELECT id FROM work_items WHERE ` + strings.Join(scopeParts, " AND ") + ` ORDER BY updated_at DESC LIMIT 5`
	rows, err := l.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil && id != "" {
			ids = append(ids, id)
		}
	}
	return ids, rows.Err()
}

// f20EvalBenchmarkAdapter wires F20 selfimprove.Engine.Benchmark to F18 eval.Service.
type f20EvalBenchmarkAdapter struct {
	evalSvc *eval.Service
	defs    *definition.PostgresStore
}

func (a *f20EvalBenchmarkAdapter) Evaluate(ctx context.Context, req selfimprove.EvalRequest) (selfimprove.EvalResult, error) {
	if a == nil || a.evalSvc == nil || a.defs == nil {
		return selfimprove.EvalResult{}, fmt.Errorf("benchmark_runner_unavailable")
	}
	fac, err := a.defs.GetFactory(ctx, req.FactoryID)
	if err != nil {
		return selfimprove.EvalResult{}, fmt.Errorf("lookup factory %s: %w", req.FactoryID, err)
	}
	candidate, err := a.candidate(ctx, fac, req)
	if err != nil {
		return selfimprove.EvalResult{}, err
	}
	budgetUSD := float64(req.BudgetTenths) / 1000
	run, _, _, err := a.evalSvc.LaunchRun(ctx, eval.LaunchInput{
		WorkspaceID:                   fac.WorkspaceID,
		FactoryID:                     fac.ID,
		DefinitionSnapshotID:          fac.DefinitionID,
		SuiteSlug:                     req.SuiteSlug,
		Configurations:                []string{"baseline", "candidate"},
		CandidateDefinitionSnapshotID: candidate,
		BudgetUSD:                     &budgetUSD,
		IdempotencyKey:                "imp:" + req.ProposalID + ":" + req.SuiteSlug,
		CreatedBy:                     "system:self_improvement",
		ProposalID:                    req.ProposalID,
	})
	if err != nil {
		return selfimprove.EvalResult{}, err
	}
	// Poll GetReport until terminal or ctx expires; fail closed if incomplete.
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		rep, rerr := a.evalSvc.GetReport(ctx, run.ID)
		if rerr == nil && (rep.Status == "completed" || rep.Status == "failed" || rep.Status == "cancelled") {
			out := selfimprove.EvalResult{BenchmarkRunID: run.ID, CandidateDefinitionID: candidate}
			if rep.Delta != nil {
				for _, c := range rep.Configurations {
					switch c.Name {
					case "baseline":
						out.BaselineScore = c.Correctness.AvgScore
					case "candidate":
						out.CandidateScore = c.Correctness.AvgScore
					}
				}
				out.PassRateDelta = rep.Delta.PassRateDelta
				out.CostDeltaTenths = rep.Delta.CostDeltaTenths
				out.DurationDeltaMS = rep.Delta.DurationDeltaMS
				out.Regressions = rep.Delta.Regressions
				out.TotalTrials = rep.Delta.CandidateTrials
				out.SucceededTrials = rep.Delta.CandidateScored
				out.UnknownTrials = rep.Delta.UnknownTrials
				out.FailedTrials = rep.Delta.FailedTrials
				out.BlockedTrials = rep.Delta.BlockedTrials
				out.CancelledTrials = rep.Delta.CancelledTrials
				out.TimeoutTrials = rep.Delta.TimeoutTrials
				out.Coverage = rep.Delta.Coverage
				out.CoverageComplete = rep.Delta.CoverageComplete
				out.FailReason = rep.Delta.FailReason
			} else if rep.Status != "completed" {
				out.FailReason = "benchmark_" + rep.Status
			}
			return out, nil
		}
		select {
		case <-ctx.Done():
			_, _ = a.evalSvc.CancelRun(context.Background(), run.ID)
			return selfimprove.EvalResult{BenchmarkRunID: run.ID, FailReason: "benchmark_timeout"}, ctx.Err()
		case <-ticker.C:
		}
	}
}

// candidate stores the definition with the proposed diff, without activating it,
// so that trials can run on it.
func (a *f20EvalBenchmarkAdapter) candidate(ctx context.Context, fac definition.Factory, req selfimprove.EvalRequest) (string, error) {
	if len(req.Candidates) != 1 {
		return "", fmt.Errorf("one candidate is needed, got %d", len(req.Candidates))
	}
	active, err := a.defs.Snapshot(ctx, fac.DefinitionID)
	if err != nil {
		return "", err
	}
	files, err := selfimprove.ApplyDiff(active.Files, req.Candidates[0])
	if err != nil {
		return "", err
	}
	fsys := fstest.MapFS{}
	for _, f := range files {
		fsys[f.Path] = &fstest.MapFile{Data: []byte(f.Content)}
	}
	res, diags := definition.Validate(fsys, definition.Options{WorkspaceID: fac.WorkspaceID})
	if !res.OK {
		return "", fmt.Errorf("the proposed definition is invalid: %v", diags)
	}
	tx, err := a.defs.BeginTx(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	snap, err := a.defs.CreateDefinition(ctx, tx, definition.Snapshot{
		FactoryID: fac.ID, WorkspaceID: fac.WorkspaceID, SHA256: res.SHA256, SchemaVersion: res.SchemaVersion, Origin: "managed",
		ParentID: active.ID, AppliedBy: "system:self_improvement", AppliedAt: time.Now().UTC(), Files: files, Summary: res.Summary,
	}, definition.ValidatorVersion, "Not applied: proposal "+req.ProposalID)
	if err != nil {
		return "", err
	}
	return snap.ID, tx.Commit(ctx)
}

// f20MemberProvider reads workspace human reviewers from the Postgres principals
// registry (0031_principals_registry.sql) for F20 reviewerType=team|custom.
type f20MemberProvider struct {
	pool *pgxpool.Pool
}

func (m *f20MemberProvider) ReviewerPool(ctx context.Context, workspaceID, reviewerType string, emails []string) ([]selfimprove.Reviewer, error) {
	if m == nil || m.pool == nil || workspaceID == "" {
		return nil, nil
	}
	rows, err := m.pool.Query(ctx, `
		SELECT principal_id, email, flags, workspaces
		  FROM principals
		 WHERE kind = 'human' AND suspended = FALSE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	wantEmails := map[string]bool{}
	for _, e := range emails {
		if norm := strings.ToLower(strings.TrimSpace(e)); norm != "" {
			wantEmails[norm] = true
		}
	}
	var out []selfimprove.Reviewer
	for rows.Next() {
		var id, email string
		var flagsRaw, wsRaw []byte
		if rows.Scan(&id, &email, &flagsRaw, &wsRaw) != nil {
			continue
		}
		var workspaces, flags []string
		_ = json.Unmarshal(wsRaw, &workspaces)
		_ = json.Unmarshal(flagsRaw, &flags)
		inWS := false
		for _, w := range workspaces {
			if w == workspaceID || w == "*" {
				inWS = true
				break
			}
		}
		if !inWS {
			continue
		}
		role := "member"
		for _, f := range flags {
			if f == "admin" || f == "owner" || f == "aegis:admin" {
				role = "admin"
				break
			}
		}
		if reviewerType == "custom" && len(wantEmails) > 0 && !wantEmails[strings.ToLower(strings.TrimSpace(email))] {
			continue
		}
		if reviewerType == "admin" && role != "admin" {
			continue
		}
		out = append(out, selfimprove.Reviewer{
			ID:     id,
			Email:  email,
			Role:   role,
			Active: true,
		})
	}
	return out, rows.Err()
}

func (m *f20MemberProvider) ResolveGitHubLogin(_ context.Context, r selfimprove.Reviewer) (string, error) {
	if r.GitHubLogin != "" {
		return r.GitHubLogin, nil
	}
	if idx := strings.IndexByte(r.Email, '@'); idx > 0 {
		return r.Email[:idx], nil
	}
	return r.ID, nil
}

// f20GitPRAdapter bridges selfimprove.GitPRAdapter to the F19 GitHub client
// (active only when AEGIS_GITHUB_TOKEN or GitHub App credentials are set).
type f20GitPRAdapter struct {
	client *ghclient.Client
	defs   *definition.PostgresStore
}

func newF20GitPRAdapter(client *ghclient.Client, defs *definition.PostgresStore) selfimprove.GitPRAdapter {
	if client == nil {
		return nil
	}
	return &f20GitPRAdapter{client: client, defs: defs}
}

// CreatePullRequest puts the proposed definition on a branch of the repository
// that the factory is defined in, and opens a draft.
func (a *f20GitPRAdapter) CreatePullRequest(ctx context.Context, req selfimprove.PRRequest) (selfimprove.PRResult, error) {
	fac, err := a.defs.GetFactory(ctx, req.FactoryID)
	if err != nil {
		return selfimprove.PRResult{}, err
	}
	repo, ok := strings.CutPrefix(fac.GitRepo, "github.com:")
	if !ok || fac.Source != "git" {
		return selfimprove.PRResult{}, selfimprove.ErrNoRepository
	}
	active, err := a.defs.Snapshot(ctx, fac.DefinitionID)
	if err != nil {
		return selfimprove.PRResult{}, err
	}
	files, err := selfimprove.ApplyDiff(active.Files, req.Diff)
	if err != nil {
		return selfimprove.PRResult{}, err
	}
	head, err := a.client.BranchHead(ctx, repo, fac.GitRef)
	if err != nil || head == "" {
		return selfimprove.PRResult{}, fmt.Errorf("branch %s of %s: not found (%w)", fac.GitRef, repo, err)
	}
	tree, err := a.client.CommitTree(ctx, repo, head)
	if err != nil {
		return selfimprove.PRResult{}, err
	}
	before, after := map[string]string{}, map[string]bool{}
	for _, f := range active.Files {
		before[f.Path] = f.Content
	}
	var entries []ghclient.TreeEntry
	for _, f := range files {
		after[f.Path] = true
		if old, exists := before[f.Path]; exists && old == f.Content {
			continue
		}
		if found := integration.SecretsIn(f.Content); len(found) > 0 {
			return selfimprove.PRResult{}, fmt.Errorf("%s contains what looks like a credential", f.Path)
		}
		sha, err := a.client.CreateBlob(ctx, repo, []byte(f.Content), req.FactoryID)
		if err != nil {
			return selfimprove.PRResult{}, err
		}
		entries = append(entries, ghclient.TreeEntry{Path: path.Join(fac.GitPath, f.Path), Mode: "100644", SHA: sha})
	}
	for p := range before {
		if !after[p] {
			entries = append(entries, ghclient.TreeEntry{Path: path.Join(fac.GitPath, p)})
		}
	}
	if tree, err = a.client.CreateTree(ctx, repo, tree, entries, req.FactoryID); err != nil {
		return selfimprove.PRResult{}, err
	}
	commit, err := a.client.CreateCommit(ctx, repo, req.Title, tree, head, req.FactoryID)
	if err != nil {
		return selfimprove.PRResult{}, err
	}
	if err := a.client.CreateBranch(ctx, repo, req.Head, commit, req.FactoryID, ""); err != nil {
		return selfimprove.PRResult{}, err
	}
	pr, err := a.client.OpenDraft(ctx, repo, req.Title, req.Head, fac.GitRef, req.Body, req.FactoryID)
	if err != nil {
		return selfimprove.PRResult{}, err
	}
	return selfimprove.PRResult{ID: fmt.Sprintf("%s#%d", repo, pr.Number), Number: pr.Number, URL: pr.HTMLURL, Repo: repo, Branch: req.Head}, nil
}

func (a *f20GitPRAdapter) RequestReviewers(ctx context.Context, repo string, number int, logins []string) error {
	if a == nil || a.client == nil || len(logins) == 0 {
		return nil
	}
	return a.client.RequestReviewers(ctx, repo, number, logins, "", "")
}

func f20PRRepoAllowlistFromEnv() []string {
	raw := strings.TrimSpace(os.Getenv("AEGIS_ARTIFACT_PR_REPO_ALLOWLIST"))
	if raw == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// f20CapabilityVerifierFromRouter uses the process capability JWT issuer when
// configured (via router.GetCapabilityJWTIssuer / SetCapabilityJWTIssuer).
type f20CapabilityVerifier struct {
	verify func(ctx context.Context, raw string) (capability.Claims, error)
}

func (v *f20CapabilityVerifier) Verify(ctx context.Context, raw string) (capability.Claims, error) {
	if v == nil || v.verify == nil {
		return capability.Claims{}, fmt.Errorf("capability verifier unconfigured")
	}
	return v.verify(ctx, raw)
}

func newF20CapabilityVerifier() interface {
	Verify(ctx context.Context, raw string) (capability.Claims, error)
} {
	return &f20CapabilityVerifier{verify: router.VerifyCapabilityToken}
}
