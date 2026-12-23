// Package pgsource adapts the F19 automations table (migration 0020) to the
// integration.AutomationSource, automation.CronStore and factory route seams
// without introducing an import cycle between integration and automation (R15).
package pgsource

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresAutomationSource reads materialized F19 automations from migration 0020
// for webhook fan-out, factory GET routes and cron ticks.
type PostgresAutomationSource struct {
	pool *pgxpool.Pool
}

func NewPostgresAutomationSource(pool *pgxpool.Pool) *PostgresAutomationSource {
	return &PostgresAutomationSource{pool: pool}
}

const automationCols = `a.id, a.workspace_id, COALESCE(a.factory_id,''), a.enabled,
	COALESCE(a.trigger_kind,''), COALESCE(a.trigger_spec,'{}'::jsonb),
	COALESCE(a.target_worker,''), COALESCE(a.target_stage,''),
	COALESCE(a.target_overrides,'{}'::jsonb), COALESCE(a.definition_snapshot_id,''),
	a.task_template, COALESCE(a.display_name,''), COALESCE(a.trigger_index,0),
	COALESCE(a.last_run_id,''), COALESCE(a.last_status,''), COALESCE(a.last_occurrence,''),
	a.last_fired_at, a.created_at,
	COALESCE(a.skip_reason,''), COALESCE(a.is_test,FALSE), COALESCE(a.paused_connection,FALSE)`

func scanFactoryAutomation(row interface{ Scan(...any) error }) (automation.FactoryAutomation, string, error) {
	var a automation.FactoryAutomation
	var kind string
	var spec, overrides, template []byte
	err := row.Scan(&a.ID, &a.WorkspaceID, &a.FactoryID, &a.Enabled, &kind,
		&spec, &a.TargetWorker, &a.TargetStage, &overrides, &a.DefinitionSnapshotID,
		&template, &a.DisplayName, &a.TriggerIndex, &a.LastRunID, &a.LastStatus,
		&a.LastOccurrence, &a.LastFiredAt, &a.CreatedAt,
		&a.SkipReason, &a.IsTest, &a.PausedConnection)
	if err != nil {
		return automation.FactoryAutomation{}, "", err
	}
	a.TriggerSpec = map[string]any{}
	_ = json.Unmarshal(spec, &a.TriggerSpec)
	a.TargetOverrides = map[string]any{}
	_ = json.Unmarshal(overrides, &a.TargetOverrides)
	var tmpl struct {
		Prompt string `json:"prompt"`
	}
	_ = json.Unmarshal(template, &tmpl)
	a.Prompt = tmpl.Prompt
	return a, kind, nil
}

// ListForEvent feeds integration.Processor (D19.2: every matching automation fires).
func (s *PostgresAutomationSource) ListForEvent(ctx context.Context, workspaceID, source string) ([]integration.AutomationRow, error) {
	if s == nil || s.pool == nil {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT `+automationCols+` FROM automations a
		WHERE a.enabled = TRUE AND COALESCE(a.paused_connection, FALSE) = FALSE
		  AND a.trigger_kind IN ('event','webhook','db_change')
		  AND ($1 = '' OR a.workspace_id = $1)`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []integration.AutomationRow{}
	for rows.Next() {
		a, kind, serr := scanFactoryAutomation(rows)
		if serr != nil {
			return nil, serr
		}
		provider, _ := a.TriggerSpec["provider"].(string)
		if kind == "event" || kind == "webhook" || strings.EqualFold(provider, source) {
			// Filter engine validates provider/event/AND filters per delivery.
			out = append(out, integration.AutomationRow{
				AutomationID: a.ID, FactoryID: a.FactoryID, WorkspaceID: a.WorkspaceID,
				Name: a.DisplayName, Enabled: a.Enabled, TriggerKind: kind,
				TriggerSpec: a.TriggerSpec, TargetWorker: a.TargetWorker,
				TargetStage: a.TargetStage, TargetOverrides: a.TargetOverrides,
				DefinitionSnapshotID: a.DefinitionSnapshotID,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AutomationID < out[j].AutomationID })
	return out, nil
}

// ListByFactory / GetAutomation feed router.FactoryIntegrationDeps (§6.2).
func (s *PostgresAutomationSource) ListByFactory(ctx context.Context, factoryID string) ([]automation.FactoryAutomation, error) {
	if s == nil || s.pool == nil {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT `+automationCols+` FROM automations a
		WHERE a.factory_id = $1 ORDER BY a.created_at, a.id`, factoryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []automation.FactoryAutomation{}
	for rows.Next() {
		a, _, serr := scanFactoryAutomation(rows)
		if serr != nil {
			return nil, serr
		}
		out = append(out, a)
	}
	return out, nil
}

func (s *PostgresAutomationSource) GetAutomation(ctx context.Context, automationID string) (automation.FactoryAutomation, error) {
	if s == nil || s.pool == nil {
		return automation.FactoryAutomation{}, fmt.Errorf("automation source unavailable")
	}
	a, _, err := scanFactoryAutomation(s.pool.QueryRow(ctx, `SELECT `+automationCols+` FROM automations a WHERE a.id = $1`, automationID))
	return a, err
}

// ListCron / MarkFiredIfAbsent feed automation.CronTick (F19 §7.5).
func (s *PostgresAutomationSource) ListCron(ctx context.Context) ([]automation.FactoryAutomation, error) {
	if s == nil || s.pool == nil {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT `+automationCols+` FROM automations a
		WHERE a.enabled = TRUE AND COALESCE(a.paused_connection, FALSE) = FALSE
		  AND a.trigger_kind = 'cron'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []automation.FactoryAutomation{}
	for rows.Next() {
		a, _, serr := scanFactoryAutomation(rows)
		if serr != nil {
			return nil, serr
		}
		out = append(out, a)
	}
	return out, nil
}

func (s *PostgresAutomationSource) MarkFiredIfAbsent(ctx context.Context, id, occurrence string, at time.Time) (bool, error) {
	if s == nil || s.pool == nil {
		return false, nil
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE automations SET last_occurrence = $2, last_fired_at = $3, last_status = 'fired', updated_at = $3
		WHERE id = $1 AND last_occurrence IS DISTINCT FROM $2`, id, occurrence, at)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// CreateUnpublished materializes import/clone template rows with enabled=false
// and last_status='unpublished' (D19.12). The DB trigger_kind CHECK inherited
// from 0020 has no db_change value (R7 forbids editing shipped migrations), so
// db_change is stored as trigger_kind='event' with
// trigger_spec.trigger_kind='db_change', which the router reads first.
func (s *PostgresAutomationSource) CreateUnpublished(ctx context.Context, rows []automation.FactoryAutomation) error {
	if s == nil || s.pool == nil {
		return fmt.Errorf("automation source unavailable")
	}
	for _, r := range rows {
		if r.ID == "" || r.WorkspaceID == "" {
			return fmt.Errorf("materialize: id and workspace_id are required")
		}
		kind := r.TriggerSpec["trigger_kind"]
		kindStr, _ := kind.(string)
		if kindStr == "" {
			kindStr = "event"
		}
		dbKind := kindStr
		switch dbKind {
		case "cron", "interval", "event", "webhook":
		default:
			dbKind = "event"
		}
		spec, err := json.Marshal(r.TriggerSpec)
		if err != nil {
			return err
		}
		overrides, _ := json.Marshal(map[string]any{})
		template, _ := json.Marshal(map[string]any{"prompt": r.Prompt})
		createdBy := r.CreatedBy
		if createdBy == "" {
			createdBy = "system:import"
		}
		_, err = s.pool.Exec(ctx, `
			INSERT INTO automations
			  (id, workspace_id, enabled, trigger_kind, task_template, factory_id,
			   name, display_name, trigger_spec, target_worker, target_stage,
			   target_overrides, definition_snapshot_id, last_status, created_by)
			VALUES ($1,$2,FALSE,$3,$4,NULLIF($5,''),NULLIF($6,''),NULLIF($7,''),
			        $8::jsonb,NULLIF($9,''),NULLIF($10,''),$11::jsonb,NULLIF($12,''),
			        $13,$14)`,
			r.ID, r.WorkspaceID, dbKind, template, r.FactoryID, r.Name, r.DisplayName,
			spec, r.TargetWorker, r.TargetStage, overrides, r.DefinitionSnapshotID,
			automation.LastStatusUnpublished, createdBy)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *PostgresAutomationSource) Publish(ctx context.Context, id, principalID string) error {
	if s == nil || s.pool == nil {
		return fmt.Errorf("automation source unavailable")
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE automations SET enabled = TRUE, last_status = $2,
		       paused_connection = FALSE, updated_at = NOW()
		WHERE id = $1`, id, automation.LastStatusPublished)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return automation.ErrAutomationNotFound
	}
	_ = principalID
	return nil
}

func (s *PostgresAutomationSource) PauseConnection(ctx context.Context, id string) error {
	if s == nil || s.pool == nil {
		return fmt.Errorf("automation source unavailable")
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE automations SET enabled = TRUE, paused_connection = TRUE,
		       last_status = $2, updated_at = NOW()
		WHERE id = $1`, id, automation.LastStatusPausedConnection)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return automation.ErrAutomationNotFound
	}
	return nil
}

var (
	_ automation.CronStore                   = (*PostgresAutomationSource)(nil)
	_ integration.AutomationSource           = (*PostgresAutomationSource)(nil)
	_ automation.UnpublishedMaterializeStore = (*PostgresAutomationSource)(nil)
)
