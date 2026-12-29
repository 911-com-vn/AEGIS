package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/aegis/aegis/internal/factory/intake"
	"github.com/aegis/aegis/internal/factory/lessons"
	"github.com/aegis/aegis/internal/factory/publish"
)

// learnFromSuccess hears of a change that was merged and held. It teaches
// something only if it went wrong first: CI or a reviewer sent it back, or an
// earlier change of the same files failed. Everything in the lesson was
// recorded by the harness or said by a person; nothing is the agent's own
// account.
func (p *pullRequests) learnFromSuccess(ctx context.Context, r publish.Row) error {
	if r.ChangedByPerson || len(r.Files) == 0 {
		return nil // what a person corrected is a lesson already
	}
	var wrong, evidence []string
	if r.Revisions > 0 {
		rows, err := p.pool.Query(ctx, `SELECT body FROM work_item_messages WHERE work_item_id = $1 AND message_kind = 'answer' ORDER BY id`, r.WorkItemID)
		if err != nil {
			return err
		}
		messages, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, m := range messages {
			if from, said := publish.Complaint(m); from != "" {
				wrong = append(wrong, fmt.Sprintf("%s sent it back first: %s", from, clipLine(said, 160)))
				evidence = append(evidence, from+":\n"+said)
			}
		}
	}
	if len(wrong) == 0 {
		// The last change of one of these files that ended, if it failed.
		var title, state, aftermath, reason, url string
		err := p.pool.QueryRow(ctx, `
			SELECT COALESCE(card->>'why', ''), state, aftermath, closed_reason, pr_url FROM factory_publications
			WHERE factory_id = $1 AND work_item_id <> $2 AND files ?| $3::text[] AND state IN ('merged', 'closed')
				AND ended_at < $4 AND ended_at > $4 - INTERVAL '90 days'
			ORDER BY ended_at DESC LIMIT 1`, r.FactoryID, r.WorkItemID, r.Files, r.EndedAt).Scan(&title, &state, &aftermath, &reason, &url)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		what := map[string]string{intake.Reverted: "was reverted", intake.BrokeMain: "broke the checks of the branch"}[aftermath]
		if state == publish.StateClosed && reason != "" {
			what = "was refused: " + clipLine(reason, 160)
		}
		if what == "" {
			return nil
		}
		wrong = append(wrong, fmt.Sprintf("the change before it, \"%s\", %s", title, what))
		evidence = append(evidence, url, reason)
	}
	files := strings.Join(r.Files[:min(len(r.Files), 5)], ", ")
	if n := len(r.Files) - 5; n > 0 {
		files += fmt.Sprintf(" and %d more", n)
	}
	p.learn(ctx, r, lessons.Solved, fmt.Sprintf("\"%s\" was merged and held, but %s. What solved it is a change of %s.",
		clipLine(r.Card.Why, 100), strings.Join(wrong[:min(len(wrong), 2)], "; "), files), strings.TrimSpace(strings.Join(evidence, "\n\n")))
	return nil
}
