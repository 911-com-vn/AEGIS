package automation

import (
	"os"
	"slices"
	"strconv"
	"testing"
	"time"
)

func TestPostgresCreate(t *testing.T) {
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		t.Skip("set AEGIS_TEST_PG to run")
	}
	s, err := NewPostgresAutomationStore(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close(t.Context())
	for i, trig := range []Trigger{
		{Kind: TriggerInterval, IntervalSeconds: 3600},
		{Kind: TriggerDBChange, TableSlug: "leads", Ops: []string{"insert", "delete"}},
	} {
		id := "aut_test_" + strconv.FormatInt(time.Now().UnixNano(), 10) + strconv.Itoa(i)
		a := Automation{ID: id, WorkspaceID: "ws_a", Trigger: trig,
			Template: TaskTemplate{WorkspaceID: "ws_a", PrincipalID: "usr_a", Prompt: "hi"}}
		if err := s.Create(t.Context(), a); err != nil {
			t.Fatalf("%s: %v", trig.Kind, err)
		}
		got, err := s.Get(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if got.Trigger.Kind != trig.Kind || got.Trigger.TableSlug != trig.TableSlug || !slices.Equal(got.Trigger.Ops, trig.Ops) {
			t.Errorf("read back %+v, want %+v", got.Trigger, trig)
		}
	}
}
