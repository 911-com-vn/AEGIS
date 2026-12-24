package automation

import "time"

// F17-Δ9 #70: Local routine calendar preview returning the next N scheduled
// runs with deterministic spread jitter applied.

func PreviewNextRuns(expr, automationID string, start time.Time, count int, maxSpread time.Duration) ([]time.Time, error) {
	if count <= 0 {
		return nil, nil
	}
	sched, err := ParseCronExpression(expr)
	if err != nil {
		return nil, err
	}
	out := make([]time.Time, 0, count)
	cur := start.UTC()
	for i := 0; i < count; i++ {
		next := sched.Next(cur)
		if next.IsZero() {
			break
		}
		spread := ScheduleSpreadDuration(automationID, next.Format(time.RFC3339), false, maxSpread)
		out = append(out, next.Add(spread))
		cur = next
	}
	return out, nil
}
