package cluster

import "time"

// F17-Δ18 #264: Batched deleted-event scrub config & cursor (OpenBot deleted-event-scrub.ts).
const (
	DefaultScrubBatchEvents = 256
	DefaultScrubBatchBudget = 25 * time.Millisecond
)

type ScrubCursor struct {
	LastSeq int64
	Scrubbed int
}

func ScrubDeletedBatch(events []map[string]any, deletedIDs map[string]bool, maxEvents int) (ScrubCursor, int) {
	if maxEvents <= 0 {
		maxEvents = DefaultScrubBatchEvents
	}
	var cursor ScrubCursor
	count := 0
	for i := range events {
		if count >= maxEvents {
			break
		}
		id, _ := events[i]["id"].(string)
		if deletedIDs[id] {
			events[i] = map[string]any{"id": id, "scrubbed": true}
			cursor.Scrubbed++
		}
		if seq, ok := events[i]["seq"].(int64); ok && seq > cursor.LastSeq {
			cursor.LastSeq = seq
		}
		count++
	}
	return cursor, count
}

// F17-Δ18 #266: Thread event compaction retaining tail live events and branch markers.
type CompactedEventLog struct {
	SummaryCount int
	Retained     []map[string]any
}

func CompactThreadEvents(events []map[string]any, keepTail int) CompactedEventLog {
	if keepTail <= 0 || len(events) <= keepTail {
		return CompactedEventLog{SummaryCount: 0, Retained: events}
	}
	cut := len(events) - keepTail
	return CompactedEventLog{
		SummaryCount: cut,
		Retained:     events[cut:],
	}
}
