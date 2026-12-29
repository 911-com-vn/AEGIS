package memory

import (
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestSame(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		same bool
	}{
		{"Close the rows.", " close  THE \"rows\"!", true},
		{"Đóng kết nối.", "đóng KẾT nối", true},
		{"bài", "bồi", false},
		{"if x != 1", "if x == 1", false},
		{"if !ready", "if ready", false},
		{"use -f", "use f", false},
		{"v1.2", "v12", false},
	} {
		if (Same(tc.a) == Same(tc.b)) != tc.same {
			t.Errorf("%q and %q: %q, %q", tc.a, tc.b, Same(tc.a), Same(tc.b))
		}
	}
}

func TestCurateMemoryOverPostgres(t *testing.T) {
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
	st := NewPostgresStore(pool)
	ws := "ws_cur_" + time.Now().Format("150405.000000")
	now := time.Now()
	ids := map[string]string{}
	add := func(name string, e MemoryEntry, daysOld, uses int) {
		t.Helper()
		e.WorkspaceID, e.LastUsedAt = ws, now.AddDate(0, 0, -daysOld)
		saved, err := st.CreateEntry(ctx, e)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `UPDATE memory_entries SET use_count = $2, created_at = $3 WHERE id = $1`, saved.ID, uses, e.LastUsedAt); err != nil {
			t.Fatal(err)
		}
		ids[name] = saved.ID
	}
	add("oldest", MemoryEntry{ScopeKind: ScopeUser, ScopeID: "usr_a", Content: "Answer in Vietnamese", UserSaved: true}, 9, 2)
	add("newer", MemoryEntry{ScopeKind: ScopeUser, ScopeID: "usr_a", Content: "answer in vietnamese.", UserSaved: true}, 1, 3)
	add("of b", MemoryEntry{ScopeKind: ScopeUser, ScopeID: "usr_b", Content: "Answer in Vietnamese", UserSaved: true}, 1, 1)
	add("waits", MemoryEntry{ScopeKind: ScopeWorkspace, Content: "Run lint", UserSaved: true}, 9, 0)
	add("approved", MemoryEntry{ScopeKind: ScopeWorkspace, Content: "Run lint!", UserSaved: true, ApprovedBy: "usr_boss"}, 1, 0)
	add("agent old", MemoryEntry{ScopeKind: ScopeAgent, ScopeID: "agt_1", Content: "x is y"}, 200, 1)
	add("agent new", MemoryEntry{ScopeKind: ScopeAgent, ScopeID: "agt_1", Content: "y is z"}, 100, 1)
	add("person old", MemoryEntry{ScopeKind: ScopeWorkspace, Content: "Old rule", UserSaved: true, ApprovedBy: "usr_boss"}, 200, 7)
	add("locked old", MemoryEntry{ScopeKind: ScopeWorkspace, Content: "Law", UserSaved: true, Locked: true}, 200, 0)
	read := func() map[string]MemoryEntry {
		t.Helper()
		m := map[string]MemoryEntry{}
		for name, id := range ids {
			if m[name], err = st.GetEntry(ctx, ws, id); err != nil {
				t.Fatal(err)
			}
		}
		return m
	}
	if _, err := st.Curate(ctx, now); err != nil {
		t.Fatal(err)
	}
	first := read()
	type state struct {
		archived bool
		into     string
		uses     int
		ask      string
	}
	for name, want := range map[string]state{
		"oldest": {uses: 5}, "newer": {archived: true, into: ids["oldest"]}, "of b": {uses: 1},
		"approved": {}, "waits": {archived: true, into: ids["approved"]},
		"agent old": {archived: true, uses: 1}, "agent new": {uses: 1}, "person old": {uses: 7, ask: "unused"}, "locked old": {},
	} {
		e := first[name]
		if got := (state{e.Archived, e.MergedInto, e.UseCount, e.RetireProposed}); got != want {
			t.Errorf("%s = %+v, want %+v", name, got, want)
		}
	}
	if _, err := st.Curate(ctx, now); err != nil {
		t.Fatal(err)
	}
	if second := read(); !reflect.DeepEqual(first, second) {
		t.Fatalf("a second run changed something:\n%+v\n%+v", first, second)
	}
	keep := false
	if e, err := st.PatchEntry(ctx, ws, ids["person old"], PatchEntryInput{Archived: &keep}, true); err != nil || e.RetireProposed != "" || time.Since(e.LastUsedAt) > time.Hour {
		t.Fatalf("%+v %v", e, err)
	}
}
