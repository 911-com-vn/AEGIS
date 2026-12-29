package main

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aegis/aegis/internal/factory/decisions"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/factory/intake"
	"github.com/aegis/aegis/internal/factory/lessons"
	"github.com/aegis/aegis/internal/factory/publish"
	"github.com/aegis/aegis/internal/factory/selfimprove"
	"github.com/aegis/aegis/internal/factory/workitem"
)

// decisionLog writes down what is decided, where it happens. The log is a
// record: failing to write it stops nothing.
type decisionLog struct{ *decisions.PostgresStore }

func newDecisionLog(pool *pgxpool.Pool) decisionLog {
	return decisionLog{&decisions.PostgresStore{Pool: pool}}
}

func (d decisionLog) record(ctx context.Context, by string, e decisions.Entry) {
	e.MadeByKind, e.MadeBy = decisions.Maker(by)
	if _, err := d.Add(ctx, e); err != nil {
		log.Printf("gatewayd: decision %s: %v", e.Key, err)
	}
}

// onItem is workitem.Config.OnDecision: gates, and answers to agents.
func (d decisionLog) onItem(ctx context.Context, wi workitem.WorkItem, x workitem.Decision) {
	d.record(ctx, x.By, decisions.Entry{WorkspaceID: wi.WorkspaceID, FactoryID: wi.FactoryID, WorkItemID: wi.ID,
		Key: x.Key, Decision: x.Text, Reasoning: x.Reasoning, Context: x.Context})
}

// forRun is workitem.Config.Decisions. Without it the run still starts.
func (d decisionLog) forRun(ctx context.Context, wi workitem.WorkItem) string {
	text, err := d.ForRun(ctx, wi.WorkspaceID, wi.FactoryID, wi.ID, wi.Title+"\n"+wi.Body)
	if err != nil {
		log.Printf("gatewayd: decisions for %s: %v", wi.ID, err)
	}
	return text
}

func pullKey(repo string, number int, what string) string {
	return fmt.Sprintf("pr:%s#%d:%s", strings.ToLower(repo), number, what)
}

func githubLogin(login string) string {
	if login == "" {
		login = "unknown"
	}
	return "github:" + login
}

func (d decisionLog) pull(r publish.Row, what, decision string) decisions.Entry {
	e := decisions.Entry{WorkspaceID: r.WorkspaceID, FactoryID: r.FactoryID, WorkItemID: r.WorkItemID,
		Key: pullKey(r.Repo, r.PRNumber, what), Decision: fmt.Sprintf("%s pull request #%d: %s", decision, r.PRNumber, r.Card.Why), Link: r.PRURL}
	if n := len(r.Files); n > 0 {
		e.Context = "Files: " + strings.Join(r.Files[:min(n, 30)], ", ")
	}
	return e
}

// onPullEnd hears of a pull request that was merged or closed.
func (d decisionLog) onPullEnd(ctx context.Context, r publish.Row, by, why string) {
	switch r.State {
	case publish.StateMerged:
		d.record(ctx, githubLogin(by), d.pull(r, "merged", "Merged"))
	case publish.StateClosed:
		e := d.pull(r, "closed", "Refused")
		e.Reasoning = why
		d.record(ctx, githubLogin(by), e)
	}
}

// onAftermath adds to the merge what became of it.
func (d decisionLog) onAftermath(ctx context.Context, r publish.Row, outcome, why string) {
	said := map[string]string{intake.Reverted: "Reverted", intake.BrokeMain: "The checks of the branch broke after"}[outcome]
	if said == "" {
		return
	}
	// For a merge from before this log, or one that could not be written then.
	d.onPullEnd(ctx, r, "", "")
	e := d.pull(r, outcome, said)
	e.AboutKey, e.Outcome = pullKey(r.Repo, r.PRNumber, "merged"), said+". "+why
	d.record(ctx, "system:aftermath", e)
}

// onWebhookMerge writes down merges that GitHub reports, for work whose pull
// request AEGIS did not publish; the publisher knows more about its own.
func (d decisionLog) onWebhookMerge(next func(context.Context, integration.MergeInput, string)) func(context.Context, integration.MergeInput, string) {
	return func(ctx context.Context, in integration.MergeInput, workItemID string) {
		if next != nil {
			next(ctx, in, workItemID)
		}
		var own bool
		if err := d.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM factory_publications WHERE work_item_id = $1)`, workItemID).Scan(&own); err != nil {
			log.Printf("gatewayd: merge of %s#%d: %v", in.Repo, in.PRNumber, err)
		}
		if own || in.WorkspaceID == "" {
			return
		}
		d.record(ctx, githubLogin(in.MergedBy), decisions.Entry{WorkspaceID: in.WorkspaceID, FactoryID: in.FactoryID, WorkItemID: workItemID,
			Key: pullKey(in.Repo, in.PRNumber, "merged"), Decision: fmt.Sprintf("Merged pull request #%d: %s", in.PRNumber, in.Title), Link: in.PRURL})
	}
}

// onProposal is selfimprove.Engine.OnDecided.
func (d decisionLog) onProposal(ctx context.Context, p selfimprove.Proposal) {
	verb := "Accepted"
	if p.Status != selfimprove.StatusAccepted {
		verb = "Refused"
	}
	d.record(ctx, p.DecidedBy, decisions.Entry{WorkspaceID: p.WorkspaceID, FactoryID: p.FactoryID, Key: "proposal:" + p.ID,
		Decision:  fmt.Sprintf("%s the improvement of worker %s: %s", verb, p.WorkerSlug, p.Title),
		Reasoning: p.DecisionReason, Context: p.SummaryMD, Link: p.PRURL})
}

// onLesson is lessons.PostgresStore.OnDecided. A later change of mind is about
// the first decision.
func (d decisionLog) onLesson(ctx context.Context, l lessons.Lesson, before string) {
	verb := "Approved"
	switch {
	case l.State == lessons.Retired && before == lessons.Candidate:
		verb = "Refused"
	case l.State == lessons.Retired:
		verb = "Retired"
	case l.State == before:
		verb = "Reworded"
	}
	// ForRun knows entries about lessons by this prefix.
	first := "lesson:" + l.ID
	e := decisions.Entry{WorkspaceID: l.WorkspaceID, FactoryID: l.FactoryID, WorkItemID: l.WorkItemID, Key: first,
		Decision: verb + " the lesson: " + l.Text, Context: l.Evidence, Link: l.EvidenceURL}
	if before != lessons.Candidate && l.DecidedAt != nil {
		e.Key, e.AboutKey = fmt.Sprintf("%s:%d", first, l.DecidedAt.UnixMicro()), first
	}
	d.record(ctx, l.DecidedBy, e)
}
