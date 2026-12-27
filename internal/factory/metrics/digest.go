package metrics

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// DigestDecisionItem is one parked/blocked work item needing a human decision first.
type DigestDecisionItem struct {
	WorkItemID string `json:"work_item_id"`
	Title      string `json:"title"`
	State      string `json:"state"`
	Stage      string `json:"stage,omitempty"`
	Detail     string `json:"detail"`
}

// DigestPRItem is one PR ready for human review, sorted largest diff first.
type DigestPRItem struct {
	WorkItemID   string `json:"work_item_id"`
	Title        string `json:"title"`
	PRURL        string `json:"pr_url"`
	Branch       string `json:"branch,omitempty"`
	DiffAdded    int    `json:"diff_added"`
	DiffDeleted  int    `json:"diff_deleted"`
	VerifyPassed *bool  `json:"verify_passed,omitempty"`
}

// DigestTotals summarizes factory shift activity from authoritative Postgres rows.
// Nil pointer fields are rendered explicitly as "not logged".
type DigestTotals struct {
	WorkItems      int      `json:"work_items"`
	PRsReady       int      `json:"prs_ready"`
	Parked         int      `json:"parked"`
	Done           int      `json:"done"`
	CostUSD        *float64 `json:"cost_usd,omitempty"`
	ComputeMinutes *float64 `json:"compute_minutes,omitempty"`
}

// MorningDigest is the structured + ≤25-line markdown report for a factory shift (F20-Δ5).
type MorningDigest struct {
	FactoryID   string               `json:"factory_id"`
	FactoryName string               `json:"factory_name"`
	Paused      bool                 `json:"paused"`
	WindowHours int                  `json:"window_hours"`
	GeneratedAt time.Time            `json:"generated_at"`
	Decisions   []DigestDecisionItem `json:"decisions"`
	PRs         []DigestPRItem       `json:"prs"`
	Totals      DigestTotals         `json:"totals"`
	Markdown    string               `json:"markdown"`
}

// FormatMorningDigestMarkdown renders a concise, facts-only report (capped at 25 lines)
// ordered by human action priority: Decisions -> Largest-diff PRs -> Totals.
func FormatMorningDigestMarkdown(d MorningDigest) string {
	const maxLines = 25
	status := "ACTIVE"
	if d.Paused {
		status = "PAUSED"
	}
	lines := []string{
		fmt.Sprintf("# Morning Digest — %s (%s, last %dh)", d.FactoryName, status, d.WindowHours),
	}

	// 1. Decisions needed first (parked / blocked / awaiting_human).
	lines = append(lines, "## 1) Decisions needed")
	if len(d.Decisions) == 0 {
		lines = append(lines, "- none")
	} else {
		limit := 6
		for i, item := range d.Decisions {
			if i >= limit {
				lines = append(lines, fmt.Sprintf("- ... +%d more parked item(s)", len(d.Decisions)-limit))
				break
			}
			detail := strings.TrimSpace(strings.ReplaceAll(item.Detail, "\n", " "))
			if len(detail) > 120 {
				detail = detail[:117] + "..."
			}
			if detail == "" {
				detail = "no notes logged"
			}
			lines = append(lines, fmt.Sprintf("- [%s] %s (%s): %s", item.WorkItemID, item.Title, item.State, detail))
		}
	}

	// 2. PRs ready, biggest diff first.
	lines = append(lines, "## 2) PRs ready (largest diff first)")
	if len(d.PRs) == 0 {
		lines = append(lines, "- none")
	} else {
		prs := append([]DigestPRItem(nil), d.PRs...)
		sort.SliceStable(prs, func(i, j int) bool {
			di := prs[i].DiffAdded + prs[i].DiffDeleted
			dj := prs[j].DiffAdded + prs[j].DiffDeleted
			if di != dj {
				return di > dj
			}
			return prs[i].WorkItemID < prs[j].WorkItemID
		})
		limit := 8
		for i, pr := range prs {
			if i >= limit {
				lines = append(lines, fmt.Sprintf("- ... +%d more PR(s)", len(prs)-limit))
				break
			}
			verifyTag := "verify:not logged"
			if pr.VerifyPassed != nil {
				if *pr.VerifyPassed {
					verifyTag = "verify:PASS"
				} else {
					verifyTag = "verify:FAIL"
				}
			}
			lines = append(lines, fmt.Sprintf("- [%s] %s (+%d -%d, %s) %s",
				pr.WorkItemID, pr.Title, pr.DiffAdded, pr.DiffDeleted, verifyTag, pr.PRURL))
		}
	}

	// 3. Totals from Postgres facts only.
	costStr := "not logged"
	if d.Totals.CostUSD != nil {
		costStr = fmt.Sprintf("$%.2f", *d.Totals.CostUSD)
	}
	computeStr := "not logged"
	if d.Totals.ComputeMinutes != nil {
		computeStr = fmt.Sprintf("%.1f min", *d.Totals.ComputeMinutes)
	}
	lines = append(lines,
		"## 3) Totals",
		fmt.Sprintf("- tickets=%d | done=%d | prs=%d | parked=%d | cost=%s | compute=%s",
			d.Totals.WorkItems, d.Totals.Done, d.Totals.PRsReady, d.Totals.Parked, costStr, computeStr),
	)

	if len(lines) > maxLines {
		// Always preserve the Totals block at the bottom while staying <= 25 lines.
		totals := lines[len(lines)-2:]
		keep := maxLines - 3
		lines = append(append([]string{}, lines[:keep]...), "- ... (truncated to 25 lines)")
		lines = append(lines, totals...)
	}
	return strings.Join(lines, "\n")
}

// BuildMorningDigest queries Postgres for authoritative factory shift activity
// within the last `windowHours` (clamped 1..168, default 12).
func BuildMorningDigest(ctx context.Context, pool *pgxpool.Pool, factoryID string, windowHours int, now time.Time) (MorningDigest, error) {
	if pool == nil {
		return MorningDigest{}, fmt.Errorf("digest: database pool is nil")
	}
	if windowHours <= 0 {
		windowHours = 12
	}
	if windowHours > 168 {
		windowHours = 168
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	since := now.Add(-time.Duration(windowHours) * time.Hour)

	var (
		facName string
		paused  bool
	)
	if err := pool.QueryRow(ctx, `SELECT name, COALESCE(paused, FALSE) FROM factories WHERE id = $1`, factoryID).Scan(&facName, &paused); err != nil {
		return MorningDigest{}, err
	}

	digest := MorningDigest{
		FactoryID:   factoryID,
		FactoryName: facName,
		Paused:      paused,
		WindowHours: windowHours,
		GeneratedAt: now,
		Decisions:   []DigestDecisionItem{},
		PRs:         []DigestPRItem{},
	}

	rows, err := pool.Query(ctx, `
		SELECT wi.id, wi.title, wi.state, COALESCE(wi.current_stage, ''), COALESCE(wi.result, '{}'::jsonb),
		       COALESCE((
		           SELECT m.body FROM work_item_messages m
		           WHERE m.work_item_id = wi.id AND m.message_kind = 'question'
		           ORDER BY m.id DESC LIMIT 1
		       ), ''),
		       COALESCE((
		           SELECT sr.output_json->'_verify' FROM stage_runs sr
		           WHERE sr.work_item_id = wi.id AND sr.output_json ? '_verify'
		           ORDER BY sr.created_at DESC LIMIT 1
		       ), 'null'::jsonb)
		FROM work_items wi
		WHERE wi.factory_id = $1 AND wi.updated_at >= $2
		ORDER BY wi.updated_at DESC
		LIMIT 200`, factoryID, since)
	if err != nil {
		return MorningDigest{}, err
	}
	defer rows.Close()

	for rows.Next() {
		var (
			id, title, state, stage, question string
			resultRaw, verifyRaw              []byte
		)
		if scanErr := rows.Scan(&id, &title, &state, &stage, &resultRaw, &question, &verifyRaw); scanErr != nil {
			return MorningDigest{}, scanErr
		}
		digest.Totals.WorkItems++
		if state == "done" {
			digest.Totals.Done++
		}
		if state == "awaiting_human" || state == "blocked" || state == "awaiting_gate" {
			digest.Totals.Parked++
			detail := strings.TrimSpace(question)
			if detail == "" {
				detail = "state=" + state
				if stage != "" {
					detail += " at stage " + stage
				}
			}
			digest.Decisions = append(digest.Decisions, DigestDecisionItem{
				WorkItemID: id, Title: title, State: state, Stage: stage, Detail: detail,
			})
		}

		var res map[string]any
		_ = json.Unmarshal(resultRaw, &res)
		prURL, _ := res["pr_url"].(string)
		branch, _ := res["branch"].(string)
		if strings.TrimSpace(prURL) != "" {
			item := DigestPRItem{WorkItemID: id, Title: title, PRURL: prURL, Branch: branch}
			var verify map[string]any
			if json.Unmarshal(verifyRaw, &verify) == nil && verify != nil {
				if v, ok := verify["diff_added"].(float64); ok {
					item.DiffAdded = int(v)
				}
				if v, ok := verify["diff_deleted"].(float64); ok {
					item.DiffDeleted = int(v)
				}
				if p, ok := verify["passed"].(bool); ok {
					item.VerifyPassed = &p
				}
			}
			digest.PRs = append(digest.PRs, item)
		}
	}
	if err := rows.Err(); err != nil {
		return MorningDigest{}, err
	}
	sort.SliceStable(digest.PRs, func(i, j int) bool {
		di := digest.PRs[i].DiffAdded + digest.PRs[i].DiffDeleted
		dj := digest.PRs[j].DiffAdded + digest.PRs[j].DiffDeleted
		if di != dj {
			return di > dj
		}
		return digest.PRs[i].WorkItemID < digest.PRs[j].WorkItemID
	})
	digest.Totals.PRsReady = len(digest.PRs)

	// Aggregate compute minutes from stage_runs in the window.
	var totalSec *float64
	if err := pool.QueryRow(ctx, `
		SELECT SUM(EXTRACT(EPOCH FROM (COALESCE(sr.ended_at, $3) - sr.started_at)))
		FROM stage_runs sr
		JOIN work_items wi ON wi.id = sr.work_item_id
		WHERE wi.factory_id = $1 AND sr.started_at IS NOT NULL AND sr.created_at >= $2`,
		factoryID, since, now).Scan(&totalSec); err == nil && totalSec != nil && *totalSec >= 0 {
		mins := *totalSec / 60.0
		digest.Totals.ComputeMinutes = &mins
	}

	// Best-effort cost aggregation from task_budgets (if table is populated).
	var totalTenths *int64
	if err := pool.QueryRow(ctx, `
		SELECT SUM(tb.spent_tenths)
		FROM task_budgets tb
		JOIN work_items wi ON wi.budget_task_id = tb.task_id
		WHERE wi.factory_id = $1 AND wi.updated_at >= $2`,
		factoryID, since).Scan(&totalTenths); err == nil && totalTenths != nil {
		usd := float64(*totalTenths) / 1000.0
		digest.Totals.CostUSD = &usd
	}

	digest.Markdown = FormatMorningDigestMarkdown(digest)
	return digest, nil
}
