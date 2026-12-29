package lessons

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aegis/aegis/internal/memory"
)

const (
	// stale is how long a lesson may wait, or go unused, before it is retired.
	stale = 90 * 24 * time.Hour

	curator = "system:curator"
)

// Why the curator asks a person to retire a lesson.
const (
	NoBetter = "no_better" // than work that went without it
	NotUsed  = "unused"
)

// proposal says why a person should retire an active lesson, or "". s counts
// only what happened since a person last decided about it.
func proposal(s Stats, lastSeen, now time.Time) string {
	switch {
	case s.Advice() == "retire":
		return NoBetter
	case s.Uses >= EnoughUses && s.HeldOut > 0: // it helps
		return ""
	case now.Sub(lastSeen) > stale:
		return NotUsed
	}
	return ""
}

type row struct {
	Lesson
	key string
}

// Curate merges lessons of a factory with the same text and retires candidates
// that nobody approved for long. About a lesson that a person approved it only
// asks: retire_proposed is set, and taken back when it is no longer true.
func (s *PostgresStore) Curate(ctx context.Context, now time.Time) (memory.Curated, error) {
	var done memory.Curated
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var mine bool
		if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtext('aegis.lessons.curate'))`).Scan(&mine); err != nil || !mine {
			return err
		}
		// The first of a group stays: the one a person approved, then the oldest.
		rows, err := tx.Query(ctx, `
			SELECT id, factory_id, state, lesson, evidence, evidence_url, files FROM factory_lessons WHERE state IN ('candidate', 'active')
			ORDER BY state = 'active' DESC, created_at, id FOR UPDATE`)
		if err != nil {
			return err
		}
		all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
			var l row
			var files []byte
			if err := r.Scan(&l.ID, &l.FactoryID, &l.State, &l.Text, &l.Evidence, &l.EvidenceURL, &files); err != nil {
				return l, err
			}
			l.key = l.FactoryID + "\x00" + memory.Same(l.Text)
			return l, json.Unmarshal(files, &l.Files)
		})
		if err != nil {
			return err
		}
		first := map[string]*row{}
		for i := range all {
			l := &all[i]
			keep, ok := first[l.key]
			if !ok {
				first[l.key] = l
				continue
			}
			if err := merge(ctx, tx, &keep.Lesson, l.Lesson); err != nil {
				return err
			}
			done.Merged++
		}

		// A candidate whose event came back lately is not old.
		tag, err := tx.Exec(ctx, `
			UPDATE factory_lessons l SET state = 'retired', decided_by = $2, decided_at = NOW()
			WHERE state = 'candidate' AND created_at < $1
				AND NOT EXISTS (SELECT 1 FROM factory_lessons d WHERE d.merged_into = l.id AND d.created_at >= $1)`, now.Add(-stale), curator)
		if err != nil {
			return err
		}
		done.Retired = int(tag.RowsAffected())

		type asked struct{ id, was, is string }
		rows, err = tx.Query(ctx, `
			SELECT l.id, l.retire_proposed, GREATEST(COALESCE(l.decided_at, l.created_at), max(x.created_at)),
				count(*) FILTER (WHERE NOT x.held_out AND sr.output_json ? '_verify'),
				count(*) FILTER (WHERE NOT x.held_out AND (sr.output_json->'_verify'->>'passed')::boolean),
				count(*) FILTER (WHERE x.held_out AND sr.output_json ? '_verify'),
				count(*) FILTER (WHERE x.held_out AND (sr.output_json->'_verify'->>'passed')::boolean)
			FROM factory_lessons l
				LEFT JOIN factory_lesson_uses x ON x.lesson_id = l.id AND x.created_at >= COALESCE(l.decided_at, l.created_at)
				LEFT JOIN stage_runs sr ON sr.id = x.stage_run_id
			WHERE l.state = 'active' GROUP BY l.id`)
		if err != nil {
			return err
		}
		active, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (a asked, err error) {
			var n Stats
			var seen time.Time
			err = r.Scan(&a.id, &a.was, &seen, &n.Uses, &n.Passed, &n.HeldOut, &n.HeldOutPassed)
			a.is = proposal(n, seen, now)
			return a, err
		})
		if err != nil {
			return err
		}
		for _, a := range active {
			if a.is == a.was {
				continue
			}
			if _, err := tx.Exec(ctx, `UPDATE factory_lessons SET retire_proposed = $2 WHERE id = $1`, a.id, a.is); err != nil {
				return err
			}
			done.Proposed++
		}
		return nil
	})
	if err != nil {
		return memory.Curated{}, err
	}
	return done, nil
}

// merge gives what is known about one lesson to another with the same text.
func merge(ctx context.Context, tx pgx.Tx, keep *Lesson, from Lesson) error {
	if more := strings.TrimSpace(from.EvidenceURL + "\n" + from.Evidence); !strings.Contains(keep.Evidence, more) {
		keep.Evidence = cut(strings.TrimSpace(keep.Evidence+"\n\nAlso seen: "+more), maxEvidence)
	}
	for _, f := range from.Files {
		if !slices.Contains(keep.Files, f) && len(keep.Files) < maxFiles {
			keep.Files = append(keep.Files, f)
		}
	}
	files, err := json.Marshal(append([]string{}, keep.Files...))
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE factory_lessons SET evidence = $2, files = $3 WHERE id = $1`, keep.ID, keep.Evidence, files); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO factory_lesson_uses (lesson_id, stage_run_id, work_item_id, held_out, created_at)
		SELECT $1, stage_run_id, work_item_id, held_out, created_at FROM factory_lesson_uses WHERE lesson_id = $2 ON CONFLICT DO NOTHING`, keep.ID, from.ID); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE factory_lessons SET state = 'retired', merged_into = $2, retire_proposed = '', decided_by = $3, decided_at = NOW() WHERE id = $1`,
		from.ID, keep.ID, curator)
	return err
}
