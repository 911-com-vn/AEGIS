package runlog

import (
	"strings"
	"testing"
)

func TestBuildSearchHistoryQuery(t *testing.T) {
	lineage := []string{"run-child", "run-root"}

	t.Run("no_work_item_drops_stage_runs", func(t *testing.T) {
		q, args := buildSearchHistoryQuery("", "", lineage)
		if strings.Contains(q, "stage_runs") {
			t.Fatalf("expected stage_runs branch omitted when item is empty, got:\n%s", q)
		}
		if strings.Contains(q, "$1 = ''") || strings.Contains(q, "$2 = ''") {
			t.Fatalf("unexpected optional-filter predicate:\n%s", q)
		}
		if len(args) != 1 || args[0] != "run-root" {
			t.Fatalf("expected args [run-root], got %#v", args)
		}
	})

	t.Run("work_item_without_attempt_filter", func(t *testing.T) {
		q, args := buildSearchHistoryQuery("wi-1", "", lineage)
		if !strings.Contains(q, "WHERE work_item_id = $1") {
			t.Fatalf("expected direct work_item_id lookup, got:\n%s", q)
		}
		if strings.Contains(q, "subject_stage_run_id") || strings.Contains(q, "ANY(") || strings.Contains(q, "= ''") {
			t.Fatalf("unexpected optional-filter or attempt predicate:\n%s", q)
		}
		if len(args) != 1 || args[0] != "wi-1" {
			t.Fatalf("expected args [wi-1], got %#v", args)
		}
	})

	t.Run("work_item_with_tournament_attempt", func(t *testing.T) {
		q, args := buildSearchHistoryQuery("wi-1", "attempt-1", lineage)
		if !strings.Contains(q, "run_id = ANY($2) OR COALESCE(subject_stage_run_id, '') <> $3") {
			t.Fatalf("expected explicit tournament attempt predicate, got:\n%s", q)
		}
		if strings.Contains(q, "= '' AND") || strings.Contains(q, "$2 = ''") {
			t.Fatalf("unexpected optional-filter predicate:\n%s", q)
		}
		if len(args) != 3 || args[0] != "wi-1" || args[2] != "attempt-1" {
			t.Fatalf("unexpected args %#v", args)
		}
	})
}

func BenchmarkBuildSearchHistoryQuery(b *testing.B) {
	lineage := []string{"run-child", "run-root"}
	b.Run("no_item", func(b *testing.B) {
		for range b.N {
			q, args := buildSearchHistoryQuery("", "", lineage)
			if q == "" || len(args) == 0 {
				b.Fatal("empty")
			}
		}
	})
	b.Run("with_item", func(b *testing.B) {
		for range b.N {
			q, args := buildSearchHistoryQuery("wi-1", "", lineage)
			if q == "" || len(args) == 0 {
				b.Fatal("empty")
			}
		}
	})
	b.Run("with_attempt", func(b *testing.B) {
		for range b.N {
			q, args := buildSearchHistoryQuery("wi-1", "attempt-1", lineage)
			if q == "" || len(args) == 0 {
				b.Fatal("empty")
			}
		}
	})
}
