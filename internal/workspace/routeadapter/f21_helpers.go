package routeadapter

import (
	"context"
	"encoding/json"
	"time"

	"github.com/aegis/aegis/internal/workspace/backups"
	"github.com/jackc/pgx/v5/pgxpool"
)

// resolveFindingFactoryID looks up the owning scan's factory_id for a security
// finding, falling back to the workspace's most recently updated factory when
// the scan did not pin one. Prevents SecuritySvc.Fix from failing with empty
// factory_id.
func (b *Backend) resolveFindingFactoryID(ctx context.Context, workspaceID, findingID string) string {
	if b == nil {
		return ""
	}
	if b.SecurityStore != nil {
		if f, err := b.SecurityStore.GetFinding(ctx, workspaceID, findingID); err == nil && f.ScanID != "" {
			if s, serr := b.SecurityStore.GetScan(ctx, workspaceID, f.ScanID); serr == nil && s.FactoryID != "" {
				return s.FactoryID
			}
		}
	}
	if b.pool != nil && workspaceID != "" {
		var facID string
		_ = b.pool.QueryRow(ctx, `
			SELECT id FROM factories
			 WHERE workspace_id = $1 AND archived_at IS NULL
			 ORDER BY updated_at DESC LIMIT 1`, workspaceID).Scan(&facID)
		return facID
	}
	return ""
}

// pgAutomationCloner implements backups.AutomationSource against the Postgres
// automations table (0015 + 0020) so Workspace Clone copies automations in an
// unpublished (enabled = false) state (R36).
type pgAutomationCloner struct {
	pool *pgxpool.Pool
}

var _ backups.AutomationSource = (*pgAutomationCloner)(nil)

func (c *pgAutomationCloner) ListByWorkspace(ctx context.Context, workspaceID string) ([]backups.AutomationRecord, error) {
	if c == nil || c.pool == nil || workspaceID == "" {
		return nil, nil
	}
	rows, err := c.pool.Query(ctx, `
		SELECT automation_id, workspace_id, COALESCE(name, automation_id), enabled
		  FROM automations
		 WHERE workspace_id = $1 AND factory_id IS NULL
		 ORDER BY automation_id`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []backups.AutomationRecord
	for rows.Next() {
		var r backups.AutomationRecord
		if err := rows.Scan(&r.ID, &r.WorkspaceID, &r.Name, &r.Enabled); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (c *pgAutomationCloner) CloneRecords(ctx context.Context, records []backups.AutomationRecord) error {
	if c == nil || c.pool == nil || len(records) == 0 {
		return nil
	}
	for _, r := range records {
		newID, err := newID("aut_")
		if err != nil {
			return err
		}
		var trigJSON, tplJSON []byte
		if err := c.pool.QueryRow(ctx, `
			SELECT trigger_json, template_json FROM automations WHERE automation_id = $1`, r.ID).Scan(&trigJSON, &tplJSON); err != nil {
			continue
		}
		// Update template workspace_id to target workspace if present.
		var tpl map[string]any
		if json.Unmarshal(tplJSON, &tpl) == nil && tpl != nil {
			tpl["workspace_id"] = r.WorkspaceID
			if b, merr := json.Marshal(tpl); merr == nil {
				tplJSON = b
			}
		}
		now := time.Now().UTC()
		_, err = c.pool.Exec(ctx, `
			INSERT INTO automations (automation_id, workspace_id, name, enabled, trigger_json, template_json, created_at, updated_at)
			VALUES ($1, $2, $3, FALSE, $4, $5, $6, $6)`,
			newID, r.WorkspaceID, r.Name, trigJSON, tplJSON, now)
		if err != nil {
			return err
		}
	}
	return nil
}
