// Package pgsource adapts the F19 automations table (migration 0020) to the
// integration.AutomationSource, automation.CronStore and factory route seams
// without introducing an import cycle between integration and automation (R15).
package pgsource

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/jackc/pgx/v5"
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
	COALESCE(a.task_template,'{}'::jsonb), COALESCE(a.name,''), COALESCE(a.display_name,''),
	COALESCE(a.trigger_index,0), COALESCE(a.last_run_id,''), COALESCE(a.last_status,''),
	COALESCE(a.last_occurrence,''), a.last_fired_at, a.created_at,
	COALESCE(a.skip_reason,''), COALESCE(a.is_test,FALSE), COALESCE(a.paused_connection,FALSE)`

func scanFactoryAutomation(row interface{ Scan(...any) error }) (automation.FactoryAutomation, string, error) {
	var a automation.FactoryAutomation
	var kind string
	var spec, overrides, template []byte
	var lastFiredAt, createdAt sql.NullTime
	err := row.Scan(&a.ID, &a.WorkspaceID, &a.FactoryID, &a.Enabled, &kind,
		&spec, &a.TargetWorker, &a.TargetStage, &overrides, &a.DefinitionSnapshotID,
		&template, &a.Name, &a.DisplayName, &a.TriggerIndex, &a.LastRunID, &a.LastStatus,
		&a.LastOccurrence, &lastFiredAt, &createdAt,
		&a.SkipReason, &a.IsTest, &a.PausedConnection)
	if err != nil {
		return automation.FactoryAutomation{}, "", err
	}
	if lastFiredAt.Valid {
		a.LastFiredAt = lastFiredAt.Time.UTC()
	}
	if createdAt.Valid {
		a.CreatedAt = createdAt.Time.UTC()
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
	var (
		rows pgx.Rows
		err  error
	)
	if workspaceID != "" {
		rows, err = s.pool.Query(ctx, `SELECT `+automationCols+` FROM automations a
			WHERE a.enabled = TRUE AND COALESCE(a.paused_connection, FALSE) = FALSE
			  AND a.trigger_kind IN ('event','webhook','db_change')
			  AND a.workspace_id = $1`, workspaceID)
	} else {
		rows, err = s.pool.Query(ctx, `SELECT `+automationCols+` FROM automations a
			WHERE a.enabled = TRUE AND COALESCE(a.paused_connection, FALSE) = FALSE
			  AND a.trigger_kind IN ('event','webhook','db_change')`)
	}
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

func mapDBTriggerKind(spec map[string]any) string {
	kindStr, _ := spec["trigger_kind"].(string)
	if kindStr == "" {
		kindStr = "event"
	}
	switch kindStr {
	case "cron", "interval", "event", "webhook":
		return kindStr
	default:
		return "event"
	}
}

// UpsertAutomation implements automation.MaterializeStore by upserting one
// materialized F19 automation row keyed on (factory_id, name, trigger_index).
// The DB trigger_kind CHECK from 0020 has no db_change value (R7 forbids editing
// shipped migrations), so db_change is persisted as trigger_kind='event' while
// preserving trigger_spec.trigger_kind='db_change'.
func (s *PostgresAutomationSource) UpsertAutomation(ctx context.Context, row automation.FactoryAutomation) error {
	if s == nil || s.pool == nil {
		return fmt.Errorf("automation source unavailable")
	}
	if strings.TrimSpace(row.ID) == "" || strings.TrimSpace(row.WorkspaceID) == "" {
		return fmt.Errorf("materialize: id and workspace_id are required")
	}
	dbKind := mapDBTriggerKind(row.TriggerSpec)
	triggerSpec := row.TriggerSpec
	if triggerSpec == nil {
		triggerSpec = map[string]any{}
	}
	spec, err := json.Marshal(triggerSpec)
	if err != nil {
		return err
	}
	targetOverrides := row.TargetOverrides
	if targetOverrides == nil {
		targetOverrides = map[string]any{}
	}
	overrides, err := json.Marshal(targetOverrides)
	if err != nil {
		return err
	}
	template, err := json.Marshal(map[string]any{"prompt": row.Prompt})
	if err != nil {
		return err
	}
	createdBy := strings.TrimSpace(row.CreatedBy)
	if createdBy == "" {
		createdBy = "system:factory"
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO automations
		  (id, workspace_id, enabled, trigger_kind, task_template, factory_id,
		   name, display_name, trigger_index, trigger_spec, target_worker, target_stage,
		   target_overrides, definition_snapshot_id, last_status, created_by)
		VALUES ($1,$2,$3,$4,$5::jsonb,NULLIF($6,''),NULLIF($7,''),NULLIF($8,''),$9,
		        $10::jsonb,NULLIF($11,''),NULLIF($12,''),$13::jsonb,NULLIF($14,''),
		        CASE WHEN $3 THEN 'published' ELSE 'disabled' END,$15)
		ON CONFLICT (factory_id, name, trigger_index) WHERE factory_id IS NOT NULL
		DO UPDATE SET
		  workspace_id           = EXCLUDED.workspace_id,
		  enabled                = EXCLUDED.enabled,
		  trigger_kind           = EXCLUDED.trigger_kind,
		  task_template          = EXCLUDED.task_template,
		  display_name           = EXCLUDED.display_name,
		  trigger_spec           = EXCLUDED.trigger_spec,
		  target_worker          = EXCLUDED.target_worker,
		  target_stage           = EXCLUDED.target_stage,
		  target_overrides       = EXCLUDED.target_overrides,
		  definition_snapshot_id = EXCLUDED.definition_snapshot_id,
		  last_status            = CASE
		    WHEN EXCLUDED.enabled THEN 'published'
		    ELSE COALESCE(automations.last_status, 'disabled')
		  END,
		  updated_at             = NOW()`,
		row.ID, row.WorkspaceID, row.Enabled, dbKind, template,
		row.FactoryID, row.Name, row.DisplayName, row.TriggerIndex,
		spec, row.TargetWorker, row.TargetStage, overrides,
		row.DefinitionSnapshotID, createdBy)
	return err
}

// DisableMissing implements automation.MaterializeStore by disabling any
// previously materialized automation rows for factoryID that are absent from
// keep (rows are never deleted, preserving run/audit history; D19.4).
func (s *PostgresAutomationSource) DisableMissing(ctx context.Context, factoryID string, keep []automation.AutomationKey) (int, error) {
	if s == nil || s.pool == nil {
		return 0, fmt.Errorf("automation source unavailable")
	}
	if strings.TrimSpace(factoryID) == "" {
		return 0, nil
	}
	if len(keep) == 0 {
		tag, err := s.pool.Exec(ctx, `
			UPDATE automations
			SET enabled = FALSE, updated_at = NOW()
			WHERE factory_id = $1 AND enabled = TRUE`, factoryID)
		if err != nil {
			return 0, err
		}
		return int(tag.RowsAffected()), nil
	}
	names := make([]string, len(keep))
	indices := make([]int16, len(keep))
	for i, k := range keep {
		names[i] = k.Name
		indices[i] = int16(k.TriggerIndex)
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE automations a
		SET enabled = FALSE, updated_at = NOW()
		WHERE a.factory_id = $1
		  AND a.enabled = TRUE
		  AND NOT EXISTS (
		    SELECT 1
		    FROM UNNEST($2::text[], $3::smallint[]) AS k(name, trigger_index)
		    WHERE a.name = k.name AND a.trigger_index = k.trigger_index
		  )`, factoryID, names, indices)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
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
		dbKind := mapDBTriggerKind(r.TriggerSpec)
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
	_ automation.MaterializeStore            = (*PostgresAutomationSource)(nil)
)
