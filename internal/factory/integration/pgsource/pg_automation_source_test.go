package pgsource

import (
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

type fakeScanRow struct {
	vals []any
}

func (r fakeScanRow) Scan(dest ...any) error {
	if len(dest) != len(r.vals) {
		return fmt.Errorf("column count mismatch: got %d dests, have %d vals", len(dest), len(r.vals))
	}
	for i, d := range dest {
		v := r.vals[i]
		if scanner, ok := d.(sql.Scanner); ok {
			if err := scanner.Scan(v); err != nil {
				return fmt.Errorf("dest[%d]: %w", i, err)
			}
			continue
		}
		if v == nil {
			return fmt.Errorf("cannot scan NULL into %T at dest[%d]", d, i)
		}
		rv := reflect.ValueOf(d)
		if rv.Kind() != reflect.Ptr || rv.IsNil() {
			return fmt.Errorf("dest[%d] not a non-nil pointer: %T", i, d)
		}
		vv := reflect.ValueOf(v)
		if !vv.Type().AssignableTo(rv.Elem().Type()) {
			return fmt.Errorf("dest[%d] type %s cannot accept %s", i, rv.Elem().Type(), vv.Type())
		}
		rv.Elem().Set(vv)
	}
	return nil
}

func TestScanFactoryAutomation_NullAndNonNullLastFiredAtAndName(t *testing.T) {
	createdAt := time.Date(2026, 12, 25, 9, 0, 0, 0, time.FixedZone("UTC+7", 7*3600))
	firedAt := time.Date(2026, 12, 25, 10, 30, 0, 0, time.FixedZone("UTC+7", 7*3600))

	if !strings.Contains(automationCols, "COALESCE(a.name,'')") {
		t.Fatalf("automationCols missing COALESCE(a.name,''): %s", automationCols)
	}

	// Case 1: last_fired_at is NULL (newly materialized row).
	nullRow := fakeScanRow{vals: []any{
		"aut_fac_1_nightly_0",
		"ws_default",
		"fac_0123456789ABCDEFGHJKMNPQRS",
		true,
		"cron",
		[]byte(`{"provider":"schedule","event":"cron_fired","trigger_kind":"cron"}`),
		"foreman",
		"",
		[]byte(`{"model":"claude-sonnet-4-6"}`),
		"fdef_0123456789ABCDEFGHJKMNPQRS",
		[]byte(`{"prompt":"Triage PRs"}`),
		"nightly",
		"Nightly Triage",
		0,
		"",
		"published",
		"",
		nil,       // last_fired_at = NULL
		createdAt, // created_at
		"",
		false,
		false,
	}}
	got, kind, err := scanFactoryAutomation(nullRow)
	if err != nil {
		t.Fatalf("scanFactoryAutomation(NULL last_fired_at): %v", err)
	}
	if kind != "cron" {
		t.Fatalf("expected kind cron, got %q", kind)
	}
	if got.Name != "nightly" {
		t.Fatalf("expected Name 'nightly', got %q", got.Name)
	}
	if got.DisplayName != "Nightly Triage" || got.Prompt != "Triage PRs" {
		t.Fatalf("unexpected automation fields: %+v", got)
	}
	if !got.LastFiredAt.IsZero() {
		t.Fatalf("expected zero LastFiredAt for NULL, got %v", got.LastFiredAt)
	}
	if !got.CreatedAt.Equal(createdAt.UTC()) {
		t.Fatalf("expected CreatedAt %v, got %v", createdAt.UTC(), got.CreatedAt)
	}

	// Case 2: last_fired_at is non-null time.Time.
	nonNullRow := fakeScanRow{vals: append([]any(nil), nullRow.vals...)}
	nonNullRow.vals[17] = firedAt
	got2, _, err := scanFactoryAutomation(nonNullRow)
	if err != nil {
		t.Fatalf("scanFactoryAutomation(non-null last_fired_at): %v", err)
	}
	if got2.Name != "nightly" {
		t.Fatalf("expected Name 'nightly', got %q", got2.Name)
	}
	if !got2.LastFiredAt.Equal(firedAt.UTC()) {
		t.Fatalf("expected LastFiredAt %v, got %v", firedAt.UTC(), got2.LastFiredAt)
	}
}
