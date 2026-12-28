package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/factory/artifact"
	"github.com/aegis/aegis/internal/factory/intake"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/factory/integration/github"
	"github.com/aegis/aegis/internal/factory/publish"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/natsconn"
)

// pullRequests turns finished work items into draft pull requests.
type pullRequests struct {
	pool   *pgxpool.Pool
	store  *publish.PostgresStore
	runs   cluster.RunStore
	github *github.Client // nil without a token
}

func newPullRequests(pool *pgxpool.Pool, runs cluster.RunStore) *pullRequests {
	return &pullRequests{pool: pool, store: &publish.PostgresStore{Pool: pool}, runs: runs, github: githubFromEnv()}
}

func (p *pullRequests) record(runID string) (cluster.RunRecord, bool) {
	if p.runs == nil || runID == "" {
		return cluster.RunRecord{}, false
	}
	return p.runs.Record(runID)
}

// githubFromEnv prefers a GitHub App, whose tokens are short-lived.
func githubFromEnv() *github.Client {
	client := github.NewClient()
	client.Timeout = 30 * time.Second
	base := loopbackAPIBase(os.Getenv("AEGIS_INTEGRATION_API_BASE_URL"))
	if base != "" {
		client.BaseURL = base
	}
	app, err := github.NewAppAuthFromEnv()
	if err != nil {
		log.Printf("gatewayd: GitHub App: %v", err)
	}
	if app != nil {
		if base != "" {
			app.BaseURL = base
		}
		client.TokenProvider = app.Token
	} else if client.Token == "" {
		return nil
	}
	return client
}

// requestFunc is nil when nothing could be published; items of a factory that
// publishes then say so instead of waiting for ever.
func (p *pullRequests) requestFunc() func(context.Context, workitem.Publication) error {
	if p.github == nil {
		return nil
	}
	return func(ctx context.Context, pub workitem.Publication) error {
		issue, _ := pub.WorkItem.SourceRef["issue"].(float64)
		return p.store.Request(ctx, publish.Row{
			WorkItemID: pub.WorkItem.ID, WorkspaceID: pub.WorkItem.WorkspaceID, FactoryID: pub.WorkItem.FactoryID,
			Repo: pub.Repo, Base: pub.Base, Branch: pub.Branch, Stage: pub.Stage, RunID: pub.RunID,
			BaseSHA: pub.BaseSHA, CommitSHA: pub.CommitSHA, TreeSHA: pub.TreeSHA,
			Forbidden: pub.Forbidden, Card: p.card(pub), Closes: int(issue),
		})
	}
}

// card gathers the evidence that the harness and the reviewer produced.
func (p *pullRequests) card(pub workitem.Publication) integration.PREvidenceCard {
	num := func(k string) int {
		switch n := pub.Verify[k].(type) {
		case int:
			return n
		case float64:
			return int(n)
		}
		return 0
	}
	flag := func(k string) bool { v, _ := pub.Verify[k].(bool); return v }
	model := func(runID string) string {
		if rec, ok := p.record(runID); ok {
			return strings.Trim(rec.Engine+"/"+rec.Model, "/")
		}
		return ""
	}
	risk, _ := pub.Verify["risk_level"].(string)
	if risk == "" {
		risk = "high" // nobody looked
	}
	proof := integration.PREvidenceProof{Mode: "regression", Passed: flag("passed"), SuiteOK: flag("suite_ok"), AfterSummary: clipLine(pub.Summary, 600)}
	if pub.Verify["proof_mode"] == "red_green" {
		proof.Mode, proof.RedBeforeOK, proof.GreenAfterOK = "red_green", flag("red_before_ok"), flag("green_after_ok")
		proof.BeforeSummary = fmt.Sprintf("the new tests fail without the change (exit code %d)", num("before_exit_code"))
	}
	reasons := []string{}
	if raw, err := json.Marshal(pub.Verify["risk_reasons"]); err == nil {
		_ = json.Unmarshal(raw, &reasons)
	}
	return integration.PREvidenceCard{
		WorkspaceID: pub.WorkItem.WorkspaceID, FactoryID: pub.WorkItem.FactoryID, WorkItemID: pub.WorkItem.ID, Repo: pub.Repo,
		Why: pub.WorkItem.Title, Proof: proof, ReviewRounds: pub.ReviewRounds,
		BuilderModel: model(pub.RunID), ReviewerModel: model(pub.ReviewRunID),
		RiskLevel: risk, RiskReasons: reasons, UndoPlan: "Revert the commit that merges this pull request.",
		FilesChanged: num("files_changed"), AddedLines: num("diff_added"), DeletedLines: num("diff_deleted"),
	}
}

func clipLine(s string, limit int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > limit {
		s = strings.ToValidUTF8(s[:limit], "") + "…"
	}
	return s
}

// hold stops new agents once a factory used what it may use per day.
func (p *pullRequests) hold(ctx context.Context, factoryID string) string {
	settings, err := p.store.Settings(ctx, factoryID)
	if err != nil {
		log.Printf("gatewayd: daily limit of %s: %v", factoryID, err)
		return "the daily limit cannot be read"
	}
	if settings.DailyLimitUSD <= 0 {
		return ""
	}
	spent, err := p.store.SpentTodayUSD(ctx, factoryID)
	if err != nil {
		log.Printf("gatewayd: daily spend of %s: %v", factoryID, err)
		return "the daily spend cannot be read"
	}
	if spent < settings.DailyLimitUSD {
		return ""
	}
	return fmt.Sprintf("used %.2f of %.2f USD today", spent, settings.DailyLimitUSD)
}

// start runs the publisher until ctx ends.
func (p *pullRequests) start(ctx context.Context, items *workitem.Service, natsURL string) {
	if p.github == nil {
		log.Printf("gatewayd: publishing of pull requests is off: set AEGIS_GITHUB_TOKEN or a GitHub App")
		return
	}
	conn, err := natsconn.Connect(natsURL, "publisher")
	if err != nil {
		log.Printf("gatewayd: publishing of pull requests is off: %v", err)
		return
	}
	watchAfterMerge := newPostMergeWatcherHook(p.pool)
	prs := &pgPRUpserter{pool: p.pool}
	publisher := &publish.Publisher{
		Store: p.store, Items: items, GitHub: p.github, Fetch: publish.NATSFetcher{Conn: conn}, Hold: p.hold,
		NodeOf: func(runID string) string { rec, _ := p.record(runID); return rec.NodeID },
		OnOpen: func(ctx context.Context, r publish.Row) {
			p.saveCard(ctx, r)
			prs.UpsertPRLink(artifact.PRLinkInput{Repo: r.Repo, Number: r.PRNumber, URL: r.PRURL, Title: r.Card.Why, Branch: r.Branch, HeadSHA: r.HeadSHA, WorkItemID: r.WorkItemID})
		},
		OnEnd: func(ctx context.Context, r publish.Row, _, _ string) {
			if _, err := p.pool.Exec(ctx, `UPDATE factory_pull_requests SET state = $3, merge_commit_sha = NULLIF($4, ''),
				merged_at = CASE WHEN $3 = 'merged' THEN COALESCE(merged_at, now()) END,
				closed_at = COALESCE(closed_at, now()), updated_at = now() WHERE repo = $1 AND number = $2`, r.Repo, r.PRNumber, r.State, r.MergeSHA); err != nil {
				log.Printf("gatewayd: pull request %s#%d: %v", r.Repo, r.PRNumber, err)
			}
			if r.State == publish.StateMerged && watchAfterMerge != nil {
				watchAfterMerge(ctx, integration.MergeInput{WorkspaceID: r.WorkspaceID, FactoryID: r.FactoryID, Merged: true,
					Repo: r.Repo, PRNumber: r.PRNumber, PRURL: r.PRURL, MergeCommitSHA: r.MergeSHA}, r.WorkItemID)
			}
		},
	}
	if n, err := strconv.Atoi(os.Getenv("AEGIS_PUBLISH_POLL_SECONDS")); err == nil && n > 0 {
		publisher.Poll = time.Duration(n) * time.Second
	}
	go publisher.Run(ctx, min(10*time.Second, max(publisher.Poll, time.Second)))
	poll := 5 * time.Minute
	if publisher.Poll > 0 {
		poll = 10 * publisher.Poll
	}
	go (&intake.Intake{Store: intake.PostgresStore{PostgresStore: p.store}, Items: items, GitHub: p.github}).Run(ctx, poll)
	log.Printf("gatewayd: finished work of factories with x-aegis.publish becomes draft pull requests")
}

func (p *pullRequests) saveCard(ctx context.Context, r publish.Row) {
	proof, _ := json.Marshal(r.Card.Proof)
	reasons, _ := json.Marshal(r.Card.RiskReasons)
	c := r.Card
	if _, err := p.pool.Exec(ctx, `
		INSERT INTO factory_pr_cards (id, workspace_id, factory_id, work_item_id, pr_number, repo, why_summary, proof_json,
			review_score, review_rounds, reviewer_model, builder_model, risk_level, risk_reasons_json, undo_plan,
			files_changed, added_lines, deleted_lines, rendered_markdown)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19)`,
		fqGatewayID("prc"), r.WorkspaceID, r.FactoryID, r.WorkItemID, r.PRNumber, r.Repo, c.Why, proof,
		c.ReviewScore, c.ReviewRounds, c.ReviewerModel, c.BuilderModel, c.RiskLevel, reasons, c.UndoPlan,
		c.FilesChanged, c.AddedLines, c.DeletedLines, c.RenderMarkdown()); err != nil {
		log.Printf("gatewayd: evidence card of %s: %v", r.WorkItemID, err)
	}
}
