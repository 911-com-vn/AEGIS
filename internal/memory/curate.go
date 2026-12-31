package memory

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Unused is how long an entry may go unused before the curator looks at it.
const Unused = 180 * 24 * time.Hour

// Curated counts what one pass of a curator changed.
type Curated struct{ Merged, Retired, Proposed int }

// Same is a text without what does not change its meaning: case, spaces, and
// punctuation at the ends of words. Inside a word, and before it, punctuation
// can mean something: v1.2, --force, !ready.
func Same(text string) string {
	words := strings.Fields(strings.ToLower(text))
	kept := words[:0]
	for _, w := range words {
		w = strings.TrimRight(strings.TrimLeft(w, "\"'([{“‘«`"), "\"')]}”’»`.,;:!?…")
		if w != "" {
			kept = append(kept, w)
		}
	}
	return strings.Join(kept, " ")
}

// Curate merges active entries with the same text, archives notes of agents
// that nobody used for long, and asks a person about old entries that a person
// wrote. Locked entries are left as they are. Nothing is deleted.
func (s *PostgresStore) Curate(ctx context.Context, now time.Time) (Curated, error) {
	var done Curated
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var mine bool
		if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtext('aegis.memory.curate'))`).Scan(&mine); err != nil || !mine {
			return err
		}
		// The first of a group stays: what an admin approved, then what is
		// locked, then the oldest.
		rows, err := tx.Query(ctx, `
			SELECT id, workspace_id, scope_kind, scope_id, team_id, kind, title, content FROM memory_entries WHERE NOT archived
			ORDER BY approved_by <> '' DESC, locked DESC, created_at, id FOR UPDATE`)
		if err != nil {
			return err
		}
		first := map[[7]string]string{}
		var pairs [][2]string
		var id string
		var k [7]string
		if _, err := pgx.ForEachRow(rows, []any{&id, &k[0], &k[1], &k[2], &k[3], &k[4], &k[5], &k[6]}, func() error {
			key := k
			key[5], key[6] = Same(k[5]), Same(k[6])
			if key[6] == "" {
				return nil
			}
			if keep, ok := first[key]; ok {
				pairs = append(pairs, [2]string{keep, id})
			} else {
				first[key] = id
			}
			return nil
		}); err != nil {
			return err
		}
		if len(pairs) > 0 {
			var batch pgx.Batch
			for _, p := range pairs {
				// The uses move, so that they are not added twice if a person
				// restores the entry.
				batch.Queue(`
				UPDATE memory_entries k SET use_count = k.use_count + d.use_count, last_used_at = GREATEST(k.last_used_at, d.last_used_at),
					locked = k.locked OR d.locked, user_saved = k.user_saved OR d.user_saved, updated_at = NOW()
				FROM memory_entries d WHERE k.id = $1 AND d.id = $2`, p[0], p[1])
				batch.Queue(`UPDATE memory_entries SET archived = TRUE, use_count = 0, retire_proposed = '', merged_into = $1, updated_at = NOW() WHERE id = $2`, p[0], p[1])
			}
			br := tx.SendBatch(ctx, &batch)
			for i := 0; i < len(pairs)*2; i++ {
				if _, err := br.Exec(); err != nil {
					_ = br.Close()
					return err
				}
			}
			if err := br.Close(); err != nil {
				return err
			}
		}
		done.Merged = len(pairs)

		tag, err := tx.Exec(ctx, `
			UPDATE memory_entries SET archived = TRUE, updated_at = NOW()
			WHERE NOT archived AND NOT locked AND NOT user_saved AND scope_kind = 'agent' AND last_used_at < $1`, now.Add(-Unused))
		if err != nil {
			return err
		}
		done.Retired = int(tag.RowsAffected())
		tag, err = tx.Exec(ctx, `
			UPDATE memory_entries SET retire_proposed = CASE WHEN retire_proposed = '' THEN 'unused' ELSE '' END
			WHERE NOT archived AND (retire_proposed <> '') <> (NOT locked AND last_used_at < $1)`, now.Add(-Unused))
		done.Proposed = int(tag.RowsAffected())
		return err
	})
	if err != nil {
		return Curated{}, err
	}
	return done, nil
}
