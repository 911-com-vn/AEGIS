package routeadapter

import (
	"context"
	"encoding/json"
	"time"

	"github.com/aegis/aegis/internal/workspace/backups"
	"github.com/jackc/pgx/v5"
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
	srcIDs := make([]string, 0, len(records))
	seen := make(map[string]struct{}, len(records))
	for _, r := range records {
		if _, ok := seen[r.ID]; !ok {
			seen[r.ID] = struct{}{}
			srcIDs = append(srcIDs, r.ID)
		}
	}
	type autoPayload struct {
		trigJSON []byte
		tplJSON  []byte
	}
	payloads := make(map[string]autoPayload, len(srcIDs))
	rows, err := c.pool.Query(ctx, `
		SELECT automation_id, trigger_json, template_json
		FROM automations WHERE automation_id = ANY($1)`, srcIDs)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id string
		var trigJSON, tplJSON []byte
		if err := rows.Scan(&id, &trigJSON, &tplJSON); err == nil {
			payloads[id] = autoPayload{trigJSON: trigJSON, tplJSON: tplJSON}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	b := &pgx.Batch{}
	now := time.Now().UTC()
	for _, r := range records {
		pl, ok := payloads[r.ID]
		if !ok {
			continue
		}
		newID, err := newID("aut_")
		if err != nil {
			return err
		}
		tplJSON := pl.tplJSON
		// Update template workspace_id to target workspace if present.
		var tpl map[string]any
		if json.Unmarshal(tplJSON, &tpl) == nil && tpl != nil {
			tpl["workspace_id"] = r.WorkspaceID
			if raw, merr := json.Marshal(tpl); merr == nil {
				tplJSON = raw
			}
		}
		b.Queue(`
			INSERT INTO automations (automation_id, workspace_id, name, enabled, trigger_json, template_json, created_at, updated_at)
			VALUES ($1, $2, $3, FALSE, $4, $5, $6, $6)`,
			newID, r.WorkspaceID, r.Name, pl.trigJSON, tplJSON, now)
	}
	if b.Len() == 0 {
		return nil
	}
	br := c.pool.SendBatch(ctx, b)
	for i := 0; i < b.Len(); i++ {
		if _, err := br.Exec(); err != nil {
			_ = br.Close()
			return err
		}
	}
	return br.Close()
}
