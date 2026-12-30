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

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/decision"
	"github.com/aegis/aegis/internal/factory/artifact"
	"github.com/aegis/aegis/internal/factory/intake"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/factory/integration/github"
	"github.com/aegis/aegis/internal/factory/lessons"
	"github.com/aegis/aegis/internal/factory/publish"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/natsconn"
)

// pullRequests turns finished work items into draft pull requests.
type pullRequests struct {
	pool    *pgxpool.Pool
	store   *publish.PostgresStore
	runs    cluster.RunStore
	github  *github.Client // nil without a token
	learned *lessons.PostgresStore
	decided decisionLog
	intake   *intake.Intake
	ledger   workitem.AuditAppender
	decision *decision.Client
}

func newPullRequests(pool *pgxpool.Pool, runs cluster.RunStore) *pullRequests {
	decided := newDecisionLog(pool)
	return &pullRequests{pool: pool, store: &publish.PostgresStore{Pool: pool}, runs: runs, github: githubFromEnv(), decided: decided,
		learned: &lessons.PostgresStore{Pool: pool, OnDecided: decided.onLesson}}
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
func (p *pullRequests) start(ctx context.Context, items *workitem.Service, natsURL string, notifier approval.Notifier) {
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
	publisher.OnCorrected = func(ctx context.Context, r publish.Row, by, what string) {
		p.learn(ctx, r, lessons.Corrected, "On \""+r.Card.Why+"\" a person corrected the change: "+what, what)
	}
	ended := publisher.OnEnd
	publisher.OnEnd = func(ctx context.Context, r publish.Row, by, why string) {
		ended(ctx, r, by, why)
		p.decided.onPullEnd(ctx, r, by, why)
		if r.State == publish.StateClosed && why != "" {
			p.learn(ctx, r, lessons.Rejected, "The change \""+r.Card.Why+"\" was refused: "+why, why)
		}
	}
	go publisher.Run(ctx, min(10*time.Second, max(publisher.Poll, time.Second)))
	poll := 5 * time.Minute
	if publisher.Poll > 0 {
		poll = 10 * publisher.Poll
	}
	st := intake.PostgresStore{PostgresStore: p.store}
	p.intake = &intake.Intake{Store: st, Items: items, GitHub: p.github, Hold: items.StartHold, Ledger: p.ledger, Decision: p.decision}
	aftermath := &intake.Aftermath{Store: p.store, GitHub: p.github, OnEnd: p.onAftermath}
	go p.intake.Run(ctx, poll)
	go every(ctx, poll, func(ctx context.Context) error { return aftermath.Tick(ctx) })
	go every(ctx, min(poll, time.Hour), st.ExpireProposals)
	go every(ctx, min(poll, time.Hour), func(ctx context.Context) error { return p.sendReports(ctx, st, notifier) })
	log.Printf("gatewayd: finished work of factories with x-aegis.publish becomes draft pull requests")
}

func (p *pullRequests) onAftermath(ctx context.Context, r publish.Row, outcome, why string) {
	log.Printf("gatewayd: %s#%d after the merge: %s %s", r.Repo, r.PRNumber, outcome, clipLine(why, 200))
	p.decided.onAftermath(ctx, r, outcome, why)
	switch outcome {
	case intake.Reverted:
		p.learn(ctx, r, lessons.Reverted, "The change \""+r.Card.Why+"\" was merged and then reverted: "+why, why)
	case intake.Clean:
		if err := p.learnFromSuccess(ctx, r); err != nil {
			log.Printf("gatewayd: lesson from %s: %v", r.WorkItemID, err)
		}
	}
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

// every runs fn now and then until ctx ends.
func every(ctx context.Context, d time.Duration, fn func(context.Context) error) {
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		if err := fn(ctx); err != nil && ctx.Err() == nil {
			log.Printf("gatewayd: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (p *pullRequests) learn(ctx context.Context, r publish.Row, kind, text, evidence string) {
	if err := lessons.Capture(ctx, p.learned, lessons.Lesson{
		WorkspaceID: r.WorkspaceID, FactoryID: r.FactoryID, Kind: kind, Text: text, Evidence: evidence,
		WorkItemID: r.WorkItemID, EvidenceURL: r.PRURL, Files: r.Files,
	}); err != nil {
		log.Printf("gatewayd: lesson from %s: %v", r.WorkItemID, err)
	}
}

// lessonsFor is workitem.Config.Lessons. A lesson is help: without it the run
// still starts.
func (p *pullRequests) lessonsFor(ctx context.Context, wi workitem.WorkItem, stageRunID string, counted bool) string {
	text, err := lessons.ForRun(ctx, p.learned, wi.FactoryID, wi.ID, stageRunID, wi.Title+"\n"+wi.Body, counted)
	if err != nil {
		log.Printf("gatewayd: lessons for %s: %v", wi.ID, err)
	}
	return text
}

// onBlocked learns from work that the harness refused until the attempts ran out.
func (p *pullRequests) onBlocked(ctx context.Context, wi workitem.WorkItem, reason string) {
	if reason != "stage_entry_limit" || wi.Source == "benchmark" {
		return
	}
	tx, ok := workitem.TxFromContext(ctx)
	if !ok {
		return
	}
	var why, tail string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(output_json->'_verify'->>'prove_reason', ''), COALESCE(output_json->'_verify'->>'output_tail', '')
		FROM stage_runs WHERE work_item_id = $1 AND output_json ? '_verify' ORDER BY created_at DESC LIMIT 1`, wi.ID).Scan(&why, &tail); err != nil {
		return
	}
	if err := lessons.Capture(ctx, p.learned, lessons.Lesson{
		WorkspaceID: wi.WorkspaceID, FactoryID: wi.FactoryID, Kind: lessons.Stuck, WorkItemID: wi.ID, Evidence: tail,
		Text: strings.TrimSpace("The harness refused every attempt at \"" + wi.Title + "\". " + why),
	}); err != nil {
		log.Printf("gatewayd: lesson from %s: %v", wi.ID, err)
	}
}

// isFindingScanWorkItem reports whether wi came from a scan automation
// (scheduled cron tick or manual Console/API fire) rather than from an
// already-accepted proposal or a regular user/issue work item.
func isFindingScanWorkItem(wi workitem.WorkItem) bool {
	if wi.Source == "cron" {
		return true
	}
	if wi.Source != "automation" || wi.SourceRef == nil {
		return false
	}
	if _, fromProposal := wi.SourceRef["proposal"]; fromProposal {
		return false
	}
	autoID, _ := wi.SourceRef["automation_id"].(string)
	return strings.TrimSpace(autoID) != ""
}

// onFinished turns the findings of a scan into proposals, or work.
func (p *pullRequests) onFinished(wi workitem.WorkItem, items *workitem.Service) {
	if p.intake == nil || wi.State != workitem.StateDone || !isFindingScanWorkItem(wi) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	runs, err := items.Store().ListStageRuns(ctx, wi.ID)
	run := workitem.FinalRun(runs)
	if err != nil || run == nil {
		return
	}
	outputs, _ := run.OutputJSON["outputs"].(map[string]any)
	if outputs["findings"] == nil {
		return
	}
	snap, err := items.Store().Snapshot(ctx, wi.DefinitionSnapshotID)
	if err != nil {
		log.Printf("gatewayd: findings of %s: %v", wi.ID, err)
		return
	}
	f, stages := intake.OfSnapshot(snap)
	outcomes, err := p.intake.Findings(ctx, f, wi, run.OutputJSON, stages)
	if err != nil {
		log.Printf("gatewayd: findings of %s: %v", wi.ID, err)
	}
	if len(outcomes) == 0 {
		return
	}
	payload := map[string]any{"findings": outcomes}
	if ev := workitem.EvidenceOf(run.OutputJSON); ev != nil && ev.Commit != "" {
		payload["commit"] = ev.Commit
	}
	if err := items.RecordFindings(ctx, wi.ID, run.ID, payload); err != nil {
		log.Printf("gatewayd: findings of %s: %v", wi.ID, err)
	}
}

// sendReports sends each factory's report once a day, after midnight UTC,
// which is the morning in Vietnam.
func (p *pullRequests) sendReports(ctx context.Context, st intake.PostgresStore, notifier approval.Notifier) error {
	rows, err := p.pool.Query(ctx, `UPDATE factory_autonomy_settings SET reported_on = (NOW() AT TIME ZONE 'UTC')::date
		WHERE reported_on IS DISTINCT FROM (NOW() AT TIME ZONE 'UTC')::date RETURNING factory_id, workspace_id`)
	if err != nil {
		return err
	}
	type due struct{ factory, workspace string }
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (due, error) {
		var d due
		return d, row.Scan(&d.factory, &d.workspace)
	})
	if err != nil {
		return err
	}
	for _, d := range all {
		report, err := st.Report(ctx, d.factory, time.Now().Add(-24*time.Hour))
		if err != nil {
			return err
		}
		body, err := json.Marshal(map[string]any{"factory_id": d.factory, "text": report.Markdown(), "report": report})
		if err != nil {
			return err
		}
		if notifier != nil {
			if err := notifier.Send(ctx, d.workspace, "factory.daily_report", body); err != nil {
				log.Printf("gatewayd: daily report of %s: %v", d.factory, err)
			}
		}
	}
	return nil
}
