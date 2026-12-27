package workitem

import (
	"strconv"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/factory/definition"
)

// ShiftWindowConfig is parsed from factory.yaml x-aegis.shiftWindow (F19-Δ5).
type ShiftWindowConfig struct {
	Enabled        bool
	Timezone       string
	DispatchStart  string // HH:MM
	DispatchCutoff string // HH:MM
	WeekdaysOnly   bool
}

// ParseShiftWindow reads x-aegis.shiftWindow from a definition snapshot.
func ParseShiftWindow(snap definition.Snapshot) ShiftWindowConfig {
	tree, _ := definition.Parse(snap.Files)
	if tree == nil || tree.Factory.XAegis == nil {
		return ShiftWindowConfig{}
	}
	raw, ok := tree.Factory.XAegis["shiftWindow"].(map[string]any)
	if !ok {
		return ShiftWindowConfig{}
	}
	start, _ := raw["dispatchStart"].(string)
	cutoff, _ := raw["dispatchCutoff"].(string)
	if start == "" || cutoff == "" {
		return ShiftWindowConfig{}
	}
	tz, _ := raw["timezone"].(string)
	if strings.TrimSpace(tz) == "" {
		tz = "UTC"
	}
	weekdaysOnly, _ := raw["weekdaysOnly"].(bool)
	return ShiftWindowConfig{
		Enabled:        true,
		Timezone:       strings.TrimSpace(tz),
		DispatchStart:  start,
		DispatchCutoff: cutoff,
		WeekdaysOnly:   weekdaysOnly,
	}
}

// IsDispatchOpen reports whether new stage dispatches are allowed at `now`.
// Supports both daytime windows (09:00..17:00) and overnight windows that cross
// midnight (22:30..06:30). For overnight windows with WeekdaysOnly=true, early
// morning hours before cutoff (e.g., Saturday 02:00 of Friday's shift) belong
// to the previous day's weekday check.
func (w ShiftWindowConfig) IsDispatchOpen(now time.Time) bool {
	if !w.Enabled {
		return true
	}
	startMin, ok1 := parseHHMM(w.DispatchStart)
	cutoffMin, ok2 := parseHHMM(w.DispatchCutoff)
	if !ok1 || !ok2 {
		return true
	}
	loc, err := time.LoadLocation(w.Timezone)
	if err != nil {
		loc = time.UTC
	}
	local := now.In(loc)
	curMin := local.Hour()*60 + local.Minute()

	if startMin == cutoffMin {
		return !w.WeekdaysOnly || isWeekday(local.Weekday())
	}
	if startMin < cutoffMin {
		// Same-day window (e.g. 09:00..17:00).
		if w.WeekdaysOnly && !isWeekday(local.Weekday()) {
			return false
		}
		return curMin >= startMin && curMin < cutoffMin
	}
	// Overnight window crossing midnight (e.g. 22:30..06:30).
	if curMin >= startMin {
		if w.WeekdaysOnly && !isWeekday(local.Weekday()) {
			return false
		}
		return true
	}
	if curMin < cutoffMin {
		// Early morning tail belongs to the shift that started yesterday.
		if w.WeekdaysOnly {
			prevDay := local.AddDate(0, 0, -1).Weekday()
			if !isWeekday(prevDay) {
				return false
			}
		}
		return true
	}
	return false
}

func isWeekday(wd time.Weekday) bool {
	return wd >= time.Monday && wd <= time.Friday
}

func parseHHMM(s string) (int, bool) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 {
		return 0, false
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}
