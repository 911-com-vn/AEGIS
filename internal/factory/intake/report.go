package intake

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aegis/aegis/internal/factory/workitem"
)

// ReportItem is a work item in a report.
type ReportItem struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
	URL    string `json:"url,omitempty"`
}

// Report is what a person needs to know about the last day of a factory.
type Report struct {
	FactoryID   string       `json:"factory_id"`
	Name        string       `json:"name"`
	Since       time.Time    `json:"since"`
	Proposed    []ReportItem `json:"proposed"` // found by the factory, for a person to accept
	Waiting     []ReportItem `json:"waiting"`  // pull requests to review
	Stuck       []ReportItem `json:"stuck"`    // need a person
	Merged      []ReportItem `json:"merged"`
	Refused     []ReportItem `json:"refused"`
	Trouble     []ReportItem `json:"trouble"` // merged, then reverted or main broke
	Running     int          `json:"running"`
	NewLessons  int          `json:"new_lessons"`
	SpentUSD    float64      `json:"spent_usd"`
	LimitPerDay float64      `json:"daily_limit_usd"`
}

// Report collects what happened in a factory since a time.
func (s PostgresStore) Report(ctx context.Context, factoryID string, since time.Time) (Report, error) {
	r := Report{FactoryID: factoryID, Since: since, Proposed: []ReportItem{}, Waiting: []ReportItem{}, Stuck: []ReportItem{}, Merged: []ReportItem{}, Refused: []ReportItem{}, Trouble: []ReportItem{}}
	settings, err := s.Settings(ctx, factoryID)
	if err != nil {
		return r, err
	}
	r.LimitPerDay = settings.DailyLimitUSD
	if err := s.Pool.QueryRow(ctx, `
		SELECT f.name,
			(SELECT count(*) FROM work_items w WHERE w.factory_id = f.id AND w.state IN ('queued', 'running')),
			(SELECT count(*) FROM factory_lessons l WHERE l.factory_id = f.id AND (l.state = 'candidate' OR l.retire_proposed <> '')),
			(SELECT COALESCE(SUM(rs.cost_usd), 0) FROM stage_runs sr JOIN work_items w ON w.id = sr.work_item_id JOIN run_state rs ON rs.run_id = sr.run_id
				WHERE w.factory_id = f.id AND sr.created_at >= $2)
		FROM factories f WHERE f.id = $1`, factoryID, since).Scan(&r.Name, &r.Running, &r.NewLessons, &r.SpentUSD); err != nil {
		return r, err
	}
	proposed, err := s.Proposals(ctx, factoryID, true)
	if err != nil {
		return r, err
	}
	for _, p := range proposed {
		r.Proposed = append(r.Proposed, ReportItem{ID: p.ID, Title: p.Title, State: p.State})
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT w.id, w.title, w.state, COALESCE(p.pr_url, ''), COALESCE(p.state, ''), COALESCE(p.closed_reason, ''), COALESCE(p.aftermath, ''),
			COALESCE((SELECT e.payload->>'reason' FROM work_item_events e WHERE e.work_item_id = w.id AND e.type = 'work_item.transition' ORDER BY e.seq DESC LIMIT 1), '')
		FROM work_items w LEFT JOIN factory_publications p ON p.work_item_id = w.id
		WHERE w.factory_id = $1 AND (w.state IN ('awaiting_human', 'awaiting_gate', 'blocked') OR w.updated_at >= $2 OR p.updated_at >= $2)
		ORDER BY w.created_at LIMIT 200`, factoryID, since)
	if err != nil {
		return r, err
	}
	var it ReportItem
	var prState, closedReason, aftermath string
	_, err = pgx.ForEachRow(rows, []any{&it.ID, &it.Title, &it.State, &it.URL, &prState, &closedReason, &aftermath, &it.Reason}, func() error {
		x := it
		switch {
		case aftermath == Reverted || aftermath == BrokeMain:
			x.Reason = aftermath
			r.Trouble = append(r.Trouble, x)
		case x.State == workitem.StateBlocked || x.State == workitem.StateAwaitingGate ||
			(x.State == workitem.StateAwaitingHuman && x.Reason != workitem.ReasonAwaitingMerge && x.Reason != workitem.ReasonPublishing):
			r.Stuck = append(r.Stuck, x)
		case x.State == workitem.StateAwaitingHuman:
			x.Reason = ""
			r.Waiting = append(r.Waiting, x)
		case prState == "merged":
			x.Reason = ""
			r.Merged = append(r.Merged, x)
		case prState == "closed":
			x.Reason = closedReason
			r.Refused = append(r.Refused, x)
		}
		return nil
	})
	return r, err
}

// Markdown renders the report, empty parts left out.
func (r Report) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", r.Name)
	part := func(title string, items []ReportItem) {
		if len(items) == 0 {
			return
		}
		fmt.Fprintf(&b, "## %s (%d)\n", title, len(items))
		for _, it := range items {
			line := "- " + it.Title
			if it.URL != "" {
				line += " " + it.URL
			}
			if it.Reason != "" {
				line += " (" + it.Reason + ")"
			}
			b.WriteString(line + "\n")
		}
		b.WriteString("\n")
	}
	part("Đề xuất chờ quyết định", r.Proposed)
	part("Pull request chờ duyệt", r.Waiting)
	part("Cần người xử lý", r.Stuck)
	part("Hỏng sau khi merge", r.Trouble)
	part("Đã merge", r.Merged)
	part("Bị từ chối", r.Refused)
	fmt.Fprintf(&b, "Đang chạy: %d. Bài học chờ bạn quyết định: %d. Chi phí 24 giờ qua: %.2f USD", r.Running, r.NewLessons, r.SpentUSD)
	if r.LimitPerDay > 0 {
		fmt.Fprintf(&b, " (trần %.2f mỗi ngày)", r.LimitPerDay)
	}
	return b.String() + ".\n"
}
