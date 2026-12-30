package runlog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aegis/aegis/internal/redact"
)

const (
	maxEventBytes  = 256 << 10
	maxRunEvents   = 8 << 20 // bytes of text of one run
	maxQueuedBytes = 64 << 20
	batchEvents    = 500
	maxScanBytes   = 32 << 20 // of one search
	// gapEvent marks a run of which not every event was kept.
	gapEvent = "aegis:gap"
)

var (
	ErrBlind      = errors.New("not available in a blind review")
	ErrUnknownRun = errors.New("that run is not part of your work")
)

type event struct {
	run, id, typ, text string
	seq                int64
	streamed           bool
}

// Events writes the text of run events in batches, beside the path that handles
// them, so that a slow database does not hold up a run.
type Events struct {
	Pool *pgxpool.Pool

	in     chan event
	queued atomic.Int64
	gaps   sync.Map // run ID: an event of it was not kept
	stop   context.CancelFunc
	done   chan struct{}
}

func NewEvents(pool *pgxpool.Pool) *Events {
	ctx, cancel := context.WithCancel(context.Background())
	e := &Events{Pool: pool, in: make(chan event, 20_000), stop: cancel, done: make(chan struct{})}
	go e.write(ctx)
	return e
}

// Close writes what is waiting. Without a store it does nothing.
func (e *Events) Close() {
	if e == nil {
		return
	}
	e.stop()
	<-e.done
}

// Add takes one run event as it came from the node.
func (e *Events) Add(runID, eventID, typ string, seq int64, data []byte) {
	text, streamed := eventText(typ, data)
	if text == "" {
		return
	}
	text = redact.ScrubProviderSecrets(redact.ScrubPaymentCards(strings.ReplaceAll(text, "\x00", "")))
	if len(text) > maxEventBytes {
		text = text[:maxEventBytes] + "… (cut)"
	}
	text = strings.ToValidUTF8(text, "")
	if eventID == "" {
		eventID = fmt.Sprintf("seq:%d", seq)
	}
	n := int64(len(text))
	if e.queued.Add(n) <= maxQueuedBytes {
		select {
		case e.in <- event{run: runID, id: eventID, typ: typ, text: text, seq: seq, streamed: streamed}:
			return
		default:
		}
	}
	e.queued.Add(-n)
	e.gaps.Store(runID, true)
}

// eventText is what an agent or a tool said. It names the fields it takes: the
// results of the harness, which hold the answer to a benchmark task, are not
// for agents.
func eventText(typ string, data []byte) (text string, streamed bool) {
	var ev struct {
		Line, Text, Delta, Detail, Kind string
		ResultText                      string `json:"result_text"`
		Tool                            string
		ToolName                        string `json:"tool_name"`
		Command                         json.RawMessage
		Input                           json.RawMessage
		Error                           json.RawMessage
		Content                         json.RawMessage
		Messages                        json.RawMessage
	}
	// A field of an unexpected shape must not hide the others.
	var shape *json.UnmarshalTypeError
	if err := json.Unmarshal(data, &ev); err != nil && !errors.As(err, &shape) {
		return "", false
	}
	typ = strings.TrimPrefix(typ, "run.")
	switch {
	case typ == "output.delta" || typ == "output.chunk":
		var c struct{ Text string }
		if ev.Text+ev.Delta == "" && json.Unmarshal(ev.Content, &c) == nil && c.Text != "" {
			return c.Text, true
		}
		return ev.Text + ev.Delta + plain(ev.Content), true
	case typ == "note" && ev.Kind == "thought":
		return ev.Detail, true
	}
	var parts []string
	add := func(s string) {
		if strings.TrimSpace(s) != "" {
			parts = append(parts, s)
		}
	}
	if name := ev.Tool + ev.ToolName; name != "" {
		add("[tool] " + strings.TrimSpace(name+" "+plain(ev.Command)+plain(ev.Input)))
	}
	for _, s := range []string{ev.Line, ev.Text, ev.Delta, ev.Detail, plain(ev.Content), ev.ResultText, plain(ev.Error)} {
		add(s)
	}
	var msgs []struct {
		Role    string
		Content json.RawMessage
	}
	if json.Unmarshal(ev.Messages, &msgs) == nil {
		for _, m := range msgs {
			add(plain(m.Content))
		}
	}
	return strings.Join(parts, "\n"), false
}

// plain is a JSON string without its quotes, or any other value as it is.
func plain(raw json.RawMessage) string {
	var s string
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return string(raw)
}

func (e *Events) write(ctx context.Context) {
	defer close(e.done)
	size := map[string]int64{} // bytes kept for each run
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var batch []event
	add := func(ev event) {
		e.queued.Add(-int64(len(ev.text)))
		batch = append(batch, ev)
	}
	for {
		stopping := false
		select {
		case <-ctx.Done():
			stopping = true
		case ev := <-e.in:
			if add(ev); len(batch) < batchEvents {
				continue
			}
		case <-tick.C:
		}
		if stopping {
			for more := true; more; {
				select {
				case ev := <-e.in:
					add(ev)
				default:
					more = false
				}
			}
		}
		e.gaps.Range(func(run, _ any) bool {
			e.gaps.Delete(run)
			batch = append(batch, gapOf(run.(string)))
			return true
		})
		for len(batch) > 0 {
			fctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			err := e.flush(fctx, batch, size)
			cancel()
			var refused *pgconn.PgError
			if err == nil {
				batch = nil
			} else if log.Printf("runlog: %d run events not written: %v", len(batch), err); stopping {
				return
			} else if errors.As(err, &refused) {
				for _, ev := range batch {
					if ev.id != gapEvent {
						e.gaps.Store(ev.run, true)
					}
				}
				batch = nil
			} else {
				select { // the database is away; what does not fit in the queue leaves a gap
				case <-ctx.Done():
					stopping = true
				case <-time.After(5 * time.Second):
				}
			}
		}
		if stopping {
			return
		}
	}
}

func gapOf(run string) event {
	return event{run: run, id: gapEvent, typ: gapEvent, seq: 1 << 62, text: "[AEGIS: some events of this run were not kept]"}
}

func (e *Events) flush(ctx context.Context, batch []event, size map[string]int64) error {
	if len(size) > 5000 {
		clear(size)
	}
	add := map[string]int64{}
	var runs, ids, types, texts []string
	var seqs []int64
	var streamed []bool
	put := func(ev event) {
		runs, ids, types, texts = append(runs, ev.run), append(ids, ev.id), append(types, ev.typ), append(texts, ev.text)
		seqs, streamed = append(seqs, ev.seq), append(streamed, ev.streamed)
	}
	for _, ev := range batch {
		if _, known := size[ev.run]; !known {
			var n int64
			if err := e.Pool.QueryRow(ctx, `SELECT COALESCE(SUM(octet_length(text)), 0) FROM run_events WHERE run_id = $1`, ev.run).Scan(&n); err != nil {
				return err
			}
			size[ev.run] = n
		}
		if ev.id != gapEvent && size[ev.run]+add[ev.run]+int64(len(ev.text)) > maxRunEvents {
			ev = gapOf(ev.run)
		}
		add[ev.run] += int64(len(ev.text))
		put(ev)
	}
	if _, err := e.Pool.Exec(ctx, `INSERT INTO run_events (run_id, event_id, type, text, seq, streamed)
		SELECT * FROM unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::bigint[], $6::boolean[])
		ON CONFLICT (run_id, event_id) DO NOTHING`, runs, ids, types, texts, seqs, streamed); err != nil {
		return err
	}
	for run, n := range add {
		size[run] += n
	}
	return nil
}

// HistoryMatch is a match in the events of a run, or in the messages of the
// work item when RunID is empty.
type HistoryMatch struct {
	RunID string `json:"run_id,omitempty"`
	Stage string `json:"stage"`
	Match
}

// History is the answer to a search. The notes say what was not searched.
type History struct {
	Matches []HistoryMatch `json:"matches"`
	More    bool           `json:"more"`
	Notes   []string       `json:"notes,omitempty"`
}

// buildSearchHistoryQuery emits explicit SQL without optional `($n = '' OR ...)`
// predicates so PostgreSQL 18+ never caches a generic plan across unrelated
// search shapes (no work item, work item without tournament attempt filter, or
// work item scoped to one tournament attempt).
func buildSearchHistoryQuery(item, attemptOf string, lineage []string) (string, []any) {
	if item == "" {
		return `WITH RECURSIVE t AS (
			SELECT run_id, ''::text AS stage, ''::text AS answer, created_at FROM run_state WHERE run_id = $1
			UNION SELECT r.run_id, t.stage, '', r.created_at FROM run_state r JOIN t ON r.parent_run_id = t.run_id
		) SELECT run_id, stage, answer FROM t ORDER BY created_at DESC, run_id DESC`, []any{lineage[len(lineage)-1]}
	}
	if attemptOf == "" {
		return `WITH RECURSIVE t AS (
			SELECT run_id, stage, COALESCE(output_text, '') AS answer, created_at FROM stage_runs
			WHERE work_item_id = $1
			UNION SELECT r.run_id, t.stage, '', r.created_at FROM run_state r JOIN t ON r.parent_run_id = t.run_id
		) SELECT run_id, stage, answer FROM t ORDER BY created_at DESC, run_id DESC`, []any{item}
	}
	return `WITH RECURSIVE t AS (
		SELECT run_id, stage, COALESCE(output_text, '') AS answer, created_at FROM stage_runs
		WHERE work_item_id = $1 AND (run_id = ANY($2) OR COALESCE(subject_stage_run_id, '') <> $3)
		UNION SELECT r.run_id, t.stage, '', r.created_at FROM run_state r JOIN t ON r.parent_run_id = t.run_id
	) SELECT run_id, stage, answer FROM t ORDER BY created_at DESC, run_id DESC`, []any{item, lineage, attemptOf}
}

// SearchHistory looks in the original events of the work that a run belongs to:
// all runs of its work item, or else the runs that share its root. lineage is
// the run followed by its ancestors. The newest runs come first.
func (e *Events) SearchHistory(ctx context.Context, lineage []string, p Pattern, only string, fromLine, around int) (History, error) {
	out := History{Matches: []HistoryMatch{}}
	if len(lineage) == 0 {
		return out, ErrUnknownRun
	}
	var item, mode, attemptOf string
	err := e.Pool.QueryRow(ctx, `SELECT work_item_id, COALESCE(context_mode, 'unknown'),
			CASE WHEN purpose = 'tournament_attempt' THEN COALESCE(subject_stage_run_id, '') ELSE '' END
		FROM stage_runs WHERE run_id = ANY($1)`, lineage).Scan(&item, &mode, &attemptOf)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	if mode == "blind_review" || mode == "unknown" {
		return out, ErrBlind
	}
	type run struct{ id, stage, answer string }
	// Attempts at the same stage work apart from each other.
	query, args := buildSearchHistoryQuery(item, attemptOf, lineage)
	rows, err := e.Pool.Query(ctx, query, args...)
	if err != nil {
		return out, err
	}
	runs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (x run, err error) { return x, r.Scan(&x.id, &x.stage, &x.answer) })
	if err != nil {
		return out, err
	}
	if only != "" {
		all := runs
		runs = nil
		for _, r := range all {
			if r.id == only {
				runs = append(runs, r)
			}
		}
		if runs == nil {
			return out, ErrUnknownRun
		}
	}
	scanned, gone, gaps := 0, 0, 0
	look := func(runID, stage, text string) error {
		scanned += len(text)
		if only == "" {
			fromLine = 1
		}
		found, more, err := Search(ctx, text, p, fromLine, around, MaxMatches-len(out.Matches))
		for _, m := range found {
			out.Matches = append(out.Matches, HistoryMatch{RunID: runID, Stage: stage, Match: m})
		}
		out.More = out.More || more
		return err
	}
	if item != "" && only == "" {
		msgs, err := e.itemText(ctx, item)
		if err != nil {
			return out, err
		}
		if err := look("", "messages", msgs); err != nil {
			return out, err
		}
	}
	for i, r := range runs {
		if out.More {
			break
		}
		if scanned > maxScanBytes {
			out.Notes = append(out.Notes, fmt.Sprintf("the %d oldest runs were not searched: name one with run_id, starting with %s", len(runs)-i, r.id))
			break
		}
		text, gap, err := e.runText(ctx, r.id)
		if err != nil {
			return out, err
		}
		if gap {
			gaps++
		}
		if text == "" {
			if text = r.answer; text == "" {
				gone++
				continue
			}
		}
		if err := look(r.id, r.stage, text); err != nil {
			return out, err
		}
	}
	if gone > 0 {
		out.Notes = append(out.Notes, fmt.Sprintf("%d runs have no stored events: they had none, or these were removed with age", gone))
	}
	if gaps > 0 {
		out.Notes = append(out.Notes, fmt.Sprintf("of %d runs not every event was kept", gaps))
	}
	return out, nil
}

// runText puts the events of a run together. Pieces of a stream are joined as
// they were, so a value cut in two is found.
func (e *Events) runText(ctx context.Context, runID string) (text string, gap bool, err error) {
	rows, err := e.Pool.Query(ctx, `SELECT type, text, streamed FROM run_events WHERE run_id = $1 ORDER BY seq, id`, runID)
	if err != nil {
		return "", false, err
	}
	defer rows.Close()
	var b strings.Builder
	last := ""
	for rows.Next() {
		var typ, part string
		var streamed bool
		if err := rows.Scan(&typ, &part, &streamed); err != nil {
			return "", false, err
		}
		if typ == gapEvent {
			gap = true
			continue
		}
		if b.Len() > 0 && (!streamed || typ != last) {
			b.WriteByte('\n')
		}
		if last = typ; !streamed {
			last = ""
		}
		b.WriteString(part)
	}
	return b.String(), gap, rows.Err()
}

func (e *Events) itemText(ctx context.Context, item string) (string, error) {
	var text string
	err := e.Pool.QueryRow(ctx, `SELECT w.title || E'\n' || w.body || E'\n' || COALESCE((SELECT string_agg('[' || m.role || '] ' || m.body, E'\n' ORDER BY m.id)
		FROM work_item_messages m WHERE m.work_item_id = w.id), '') FROM work_items w WHERE w.id = $1`, item).Scan(&text)
	return text, err
}
