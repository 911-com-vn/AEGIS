package automation

import (
	"database/sql"
	"testing"
	"time"
)

type fakeScanRow struct {
	vals []any
}

func (f fakeScanRow) Scan(dest ...any) error {
	for i, d := range dest {
		v := f.vals[i]
		switch dst := d.(type) {
		case *string:
			*dst = v.(string)
		case *bool:
			*dst = v.(bool)
		case *[]byte:
			if v != nil {
				*dst = v.([]byte)
			}
		case *sql.NullInt64:
			if v == nil {
				*dst = sql.NullInt64{}
			} else {
				*dst = sql.NullInt64{Int64: v.(int64), Valid: true}
			}
		case *sql.NullString:
			if v == nil {
				*dst = sql.NullString{}
			} else {
				*dst = sql.NullString{String: v.(string), Valid: true}
			}
		case *sql.NullTime:
			if v == nil {
				*dst = sql.NullTime{}
			} else {
				*dst = sql.NullTime{Time: v.(time.Time), Valid: true}
			}
		}
	}
	return nil
}

func TestScanAutomation_HandlesNullColumnsAndCronKind(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	a, err := scanAutomation(fakeScanRow{
		vals: []any{
			"aut_fac_test_nightly_0",
			"ws_default",
			true,
			"cron",
			nil,  // interval_seconds NULL
			nil,  // task_template NULL
			nil,  // last_run_id NULL
			nil,  // last_occurrence NULL
			nil,  // last_fired_at NULL
			now,  // created_at
			nil,  // trigger_spec
			nil,  // consecutive_failures
			nil,  // auto_paused_reason
			nil,  // auto_paused_at
			nil,  // max_fires_per_hour
		},
	})
	if err != nil {
		t.Fatalf("scanAutomation failed on NULL columns: %v", err)
	}
	if a.ID != "aut_fac_test_nightly_0" || a.Trigger.Kind != TriggerCron {
		t.Fatalf("unexpected automation: %+v", a)
	}
	if a.LastRunID != "" || a.LastOccurrence != "" || !a.LastFiredAt.IsZero() {
		t.Fatalf("expected empty last-fired fields, got %+v", a)
	}
	if DueForFire(a, now) {
		t.Fatalf("cron automation must not be fired by interval DueForFire")
	}
}

func TestScanAutomation_PopulatedIntervalRow(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	a, err := scanAutomation(fakeScanRow{
		vals: []any{
			"aut_interval_1",
			"ws_default",
			true,
			"interval",
			int64(60),
			[]byte(`{"workspace_id":"ws_default","principal_id":"usr_1","prompt":"hi"}`),
			"run_123",
			"occ_1",
			now,
			now,
			[]byte(`{}`),
			int64(0),
			"",
			nil,
			int64(0),
		},
	})
	if err != nil {
		t.Fatalf("scanAutomation failed on populated row: %v", err)
	}
	if a.Trigger.Kind != TriggerInterval || a.Trigger.IntervalSeconds != 60 || a.LastRunID != "run_123" || a.Template.Prompt != "hi" {
		t.Fatalf("unexpected populated automation: %+v", a)
	}
}
