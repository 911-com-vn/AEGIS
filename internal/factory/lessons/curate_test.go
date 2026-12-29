package lessons

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestProposal(t *testing.T) {
	now := time.Now()
	old := now.Add(-2 * stale)
	helps := Stats{Uses: 30, Passed: 29, HeldOut: 8, HeldOutPassed: 4}
	for _, tc := range []struct {
		name string
		s    Stats
		seen time.Time
		want string
	}{
		{"helps", helps, now, ""},
		{"helped, long ago", helps, old, ""},
		{"no better", Stats{Uses: 20, Passed: 10, HeldOut: 4, HeldOutPassed: 2}, now, NoBetter},
		{"too early to say", Stats{Uses: 19, Passed: 0, HeldOut: 4, HeldOutPassed: 4}, now, ""},
		{"not used", Stats{}, old, NotUsed},
	} {
		if got := proposal(tc.s, tc.seen, now); got != tc.want {
			t.Errorf("%s: %q", tc.name, got)
		}
	}
}

func TestCurateLessonsOverPostgres(t *testing.T) {
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		t.Skip("set AEGIS_TEST_PG to run")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st := &PostgresStore{Pool: pool}
	uniq := strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	fac := "fac_cur_" + uniq
	defer func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM factory_lessons WHERE factory_id = $1`, fac)
	}()
	add := func(id, state, text string, daysOld int) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO factory_lessons (id, workspace_id, factory_id, state, kind, lesson, evidence, evidence_url, files, dedupe_key, decided_by, decided_at, created_at)
			VALUES ($1::text, 'ws', $2, $3, 'rejected', $4, 'said in ' || $1, 'https://x/' || $1, to_jsonb(ARRAY[$1::text]), $1, CASE WHEN $3 = 'active' THEN 'usr_a' ELSE '' END,
				CASE WHEN $3 = 'active' THEN NOW() - make_interval(days => $5) END, NOW() - make_interval(days => $5))`,
			id+uniq, fac, state, text, daysOld); err != nil {
			t.Fatal(err)
		}
	}
	add("a", Candidate, "Close the rows", 5)
	add("b", Candidate, " close  THE rows.", 2)
	add("c", Candidate, "Use --force", 1)
	add("d", Candidate, "Use force", 1)
	add("e", Candidate, "Ask first!", 9)
	add("f", Active, "ask first", 3)
	add("g", Candidate, "Nobody looked", 100)
	add("h", Active, "Approved, never used", 100)
	add("i", Candidate, "Came back", 100)
	add("j", Candidate, "Came back.", 1)
	if err := st.RecordUses(ctx, []string{"f" + uniq}, "sr_1", "wi_1", false); err != nil {
		t.Fatal(err)
	}
	read := func() map[string]Lesson {
		t.Helper()
		all, err := st.List(ctx, fac)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]Lesson{}
		for _, l := range all {
			m[strings.TrimSuffix(l.ID, uniq)] = l
		}
		return m
	}
	now := time.Now()
	if _, err := st.Curate(ctx, now); err != nil {
		t.Fatal(err)
	}
	first := read()
	for id, want := range map[string][3]string{
		"a": {Candidate}, "b": {Retired, "a"}, "c": {Candidate}, "d": {Candidate}, "e": {Retired, "f"}, "f": {Active},
		"g": {Retired}, "h": {Active, "", NotUsed}, "i": {Candidate}, "j": {Retired, "i"},
	} {
		l := first[id]
		if got := [3]string{l.State, strings.TrimSuffix(l.MergedInto, uniq), l.RetireProposed}; got != want {
			t.Errorf("%s = %v, want %v", id, got, want)
		}
	}
	if a := first["a"]; !strings.Contains(a.Evidence, "said in a") || !strings.Contains(a.Evidence, "said in b") || len(a.Files) != 2 {
		t.Errorf("evidence was not added up: %+v", a)
	}
	if f := first["f"]; f.Text != "ask first" || f.DecidedBy != "usr_a" {
		t.Errorf("the approved lesson changed: %+v", f)
	}
	if _, err := st.Curate(ctx, now); err != nil {
		t.Fatal(err)
	}
	if second := read(); !reflect.DeepEqual(first, second) {
		t.Fatalf("a second run changed something:\n%+v\n%+v", first, second)
	}
	// A person keeps it, and is not asked again tomorrow.
	if err := st.Decide(ctx, fac, "h"+uniq, Active, "", "usr_a"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Curate(ctx, now); err != nil {
		t.Fatal(err)
	}
	if h := read()["h"]; h.State != Active || h.RetireProposed != "" {
		t.Fatalf("%+v", h)
	}
}
