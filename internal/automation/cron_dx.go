package automation

import (
	"fmt"
	"strings"
	"time"
)

// CronLocation resolves trigger_spec.schedule.timezone (D19.11: default UTC).
// An invalid IANA timezone fails closed instead of silently evaluating in UTC.
func CronLocation(spec map[string]any) (*time.Location, error) {
	sched, ok := spec["schedule"].(map[string]any)
	if !ok {
		return time.UTC, nil
	}
	raw, _ := sched["timezone"].(string)
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "UTC") {
		return time.UTC, nil
	}
	loc, err := time.LoadLocation(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid cron timezone %q: %w", raw, err)
	}
	return loc, nil
}

// CronScheduleExpr returns the cron expression from trigger_spec.schedule.cron.
func CronScheduleExpr(spec map[string]any) string {
	return cronScheduleExpr(spec)
}

// CronTimezone returns the configured IANA timezone (default "UTC").
func CronTimezone(spec map[string]any) string {
	loc, err := CronLocation(spec)
	if err != nil || loc == nil {
		return "UTC"
	}
	return loc.String()
}
