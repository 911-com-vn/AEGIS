package cluster

import (
	"testing"
	"time"
)

func TestWavesHToJClusterHelpers(t *testing.T) {
	events := []map[string]any{
		{"id": "1", "seq": int64(1), "payload": "secret"},
		{"id": "2", "seq": int64(2), "payload": "keep"},
		{"id": "3", "seq": int64(3), "payload": "keep"},
	}
	cur, processed := ScrubDeletedBatch(events, map[string]bool{"1": true}, 10)
	if processed != 3 || cur.Scrubbed != 1 || events[0]["scrubbed"] != true {
		t.Fatalf("unexpected scrub result: cur=%+v processed=%d", cur, processed)
	}
	compacted := CompactThreadEvents(events, 1)
	if compacted.SummaryCount != 2 || len(compacted.Retained) != 1 {
		t.Fatalf("unexpected compaction: %+v", compacted)
	}
	plan := PlanIndexRepair([]string{"idx_a", "idx_b"}, 500, 800)
	if !plan.TooLarge {
		t.Fatal("expected TooLarge=true")
	}
	if got := FoldRunStatusEvents([]string{"queued", "started", "completed"}); got != "DONE" {
		t.Fatalf("expected DONE, got %s", got)
	}
	if ok, _ := CheckSchemaVersionRange(26, 26); !ok {
		t.Fatal("expected ok")
	}
	owned := FilterOwnedFiles("wf1", map[string]string{"a.txt": "wf1", "b.txt": "wf2"})
	if len(owned) != 1 || owned[0] != "a.txt" {
		t.Fatalf("unexpected owned files: %v", owned)
	}
	if !IsReplyWatchDue(time.Unix(0, 0), time.Unix(90_000, 0), 24*time.Hour) {
		t.Fatal("expected reply watch due")
	}
	if !HasLineageCycle(map[string]string{"a": "b", "b": "a"}, "a") {
		t.Fatal("expected lineage cycle")
	}
}
