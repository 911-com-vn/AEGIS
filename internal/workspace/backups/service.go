package backups

import (
	"context"
	"time"

	"github.com/aegis/aegis/internal/workspace"
	"github.com/aegis/aegis/internal/workspace/data"
)

// Service performs named snapshots, preview/safety restores and safe clones.
type Service struct {
	Data       DataStore
	Snapshots  SnapshotStore
	Blobs      BlobStore
	Automations AutomationSource // optional
	Now        func() time.Time
}

func (s *Service) clock() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func validKind(kind string) bool {
	return kind == KindManual || kind == KindPreAgentBulk || kind == KindPreRestoreSafe
}

// Snapshot captures the workspace data plane into a blob and records its
// metadata. Kind pre_agent_bulk is used by F21-D9 before agent bulk writes.
func (s *Service) Snapshot(ctx context.Context, workspaceID, name, kind, createdBy string) (Snapshot, error) {
	if workspaceID == "" || name == "" || createdBy == "" || !validKind(kind) {
		return Snapshot{}, ErrInvalidInput
	}
	d, err := s.Data.LoadWorkspace(ctx, workspaceID)
	if err != nil {
		return Snapshot{}, err
	}
	id, err := workspace.NewID("wbsnap_")
	if err != nil {
		return Snapshot{}, err
	}
	payload, err := encodeJSONL(d)
	if err != nil {
		return Snapshot{}, err
	}
	storageKey := id + ".jsonl"
	if err := s.Blobs.Put(ctx, storageKey, payload); err != nil {
		return Snapshot{}, err
	}
	sn := Snapshot{
		ID: id, WorkspaceID: workspaceID, Name: name, Kind: kind,
		TableCount: len(d.Tables), RecordCount: len(d.Records),
		StorageKey: storageKey, CreatedBy: createdBy, CreatedAt: s.clock(),
	}
	if err := s.Snapshots.Create(ctx, sn); err != nil {
		return Snapshot{}, err
	}
	return sn, nil
}

// PreAgentBulkSnapshot captures pre_agent_bulk_<run_id> before a bulk write.
func (s *Service) PreAgentBulkSnapshot(ctx context.Context, workspaceID, runID, createdBy string) (Snapshot, error) {
	if runID == "" {
		return Snapshot{}, ErrInvalidInput
	}
	return s.Snapshot(ctx, workspaceID, "pre_agent_bulk_"+runID, KindPreAgentBulk, createdBy)
}

func (s *Service) loadSnapshotData(ctx context.Context, workspaceID, snapshotID string) (Snapshot, data.WorkspaceData, error) {
	sn, err := s.Snapshots.Get(ctx, workspaceID, snapshotID)
	if err != nil {
		return Snapshot{}, data.WorkspaceData{}, ErrNotFound
	}
	payload, err := s.Blobs.Get(ctx, sn.StorageKey)
	if err != nil {
		return Snapshot{}, data.WorkspaceData{}, err
	}
	d, err := decodeJSONL[data.WorkspaceData](payload)
	if err != nil {
		return Snapshot{}, data.WorkspaceData{}, err
	}
	return sn, d, nil
}

// Restore either returns a non-mutating preview (preview=true) or performs a
// restore. Every restore ALWAYS takes a pre_restore_safety snapshot before
// overwriting workspace data (F21-D9 / R36).
func (s *Service) Restore(ctx context.Context, workspaceID, snapshotID string, preview bool, createdBy string) (RestoreResult, error) {
	if workspaceID == "" || snapshotID == "" || createdBy == "" {
		return RestoreResult{}, ErrInvalidInput
	}
	sn, d, err := s.loadSnapshotData(ctx, workspaceID, snapshotID)
	if err != nil {
		return RestoreResult{}, err
	}
	tables := make([]string, 0, len(d.Tables))
	for _, t := range d.Tables {
		tables = append(tables, t.Slug)
	}
	res := RestoreResult{
		Preview: preview, SnapshotID: sn.ID,
		TableCount: len(d.Tables), RecordCount: len(d.Records), Tables: tables,
	}
	if preview {
		return res, nil
	}
	safety, err := s.Snapshot(ctx, workspaceID,
		"pre_restore_safety_"+snapshotID, KindPreRestoreSafe, createdBy)
	if err != nil {
		return RestoreResult{}, err
	}
	res.SafetySnapshotID = safety.ID
	if err := s.Data.ReplaceWorkspace(ctx, workspaceID, d); err != nil {
		return RestoreResult{}, err
	}
	return res, nil
}

// Clone copies a workspace data plane with independent copy_records and
// copy_history switches. Every cloned automation is forced to_enabled=false
// (unpublished, R36).
func (s *Service) Clone(ctx context.Context, srcWorkspaceID, dstWorkspaceID string, opts CloneOptions, createdBy string) (CloneResult, error) {
	if srcWorkspaceID == "" || dstWorkspaceID == "" || srcWorkspaceID == dstWorkspaceID || createdBy == "" {
		return CloneResult{}, ErrInvalidInput
	}
	src, err := s.Data.LoadWorkspace(ctx, srcWorkspaceID)
	if err != nil {
		return CloneResult{}, err
	}
	dstCurrent, err := s.Data.LoadWorkspace(ctx, dstWorkspaceID)
	if err != nil {
		return CloneResult{}, err
	}
	if len(dstCurrent.Tables) > 0 {
		return CloneResult{}, ErrTargetNotEmpty
	}
	tableIDs := map[string]string{}
	fieldIDs := map[string]string{}
	recordIDs := map[string]string{}
	dst := data.WorkspaceData{}

	for _, t := range src.Tables {
		id, err := workspace.NewID("wtbl_")
		if err != nil {
			return CloneResult{}, err
		}
		tableIDs[t.ID] = id
		t.ID = id
		t.WorkspaceID = dstWorkspaceID
		dst.Tables = append(dst.Tables, t)
	}
	for _, f := range src.Fields {
		newTable, ok := tableIDs[f.TableID]
		if !ok {
			continue
		}
		id, err := workspace.NewID("wfld_")
		if err != nil {
			return CloneResult{}, err
		}
		fieldIDs[f.ID] = id
		f.ID = id
		f.TableID = newTable
		// Cloned AI fields are never auto-run until re-tested on the clone.
		if f.FieldType == "ai_autofill" {
			f.Config = data.NormalizeAIFieldConfig(nil)
		}
		dst.Fields = append(dst.Fields, f)
	}
	if opts.CopyRecords {
		for _, r := range src.Records {
			newTable, ok := tableIDs[r.TableID]
			if !ok {
				continue
			}
			id, err := workspace.NewID("wrec_")
			if err != nil {
				return CloneResult{}, err
			}
			recordIDs[r.ID] = id
			cloneData := map[string]any{}
			for k, v := range r.Data {
				cloneData[k] = remapLinks(v, recordIDs)
			}
			r.ID = id
			r.TableID = newTable
			r.WorkspaceID = dstWorkspaceID
			r.Data = cloneData
			r.CreatedBy = createdBy
			r.UpdatedBy = createdBy
			dst.Records = append(dst.Records, r)
		}
	}
	if opts.CopyHistory {
		for _, o := range src.Outbox {
			newTable, ok := tableIDs[o.TableID]
			if !ok {
				continue
			}
			o.WorkspaceID = dstWorkspaceID
			o.TableID = newTable
			o.TableSlug = slugForTable(dst.Tables, newTable)
			if id, ok := recordIDs[o.RecordID]; ok {
				o.RecordID = id
			}
			if !opts.CopyRecords {
				o.PreviousData = nil
				o.NewData = nil
			}
			dst.Outbox = append(dst.Outbox, o)
		}
	}
	if err := s.Data.ReplaceWorkspace(ctx, dstWorkspaceID, dst); err != nil {
		return CloneResult{}, err
	}

	res := CloneResult{
		SourceWorkspaceID: srcWorkspaceID, TargetWorkspaceID: dstWorkspaceID,
		TableCount: len(dst.Tables), RecordCount: len(dst.Records),
		UnpublishedAutomation: []string{},
	}
	if s.Automations != nil {
		autos, err := s.Automations.ListByWorkspace(ctx, srcWorkspaceID)
		if err != nil {
			return CloneResult{}, err
		}
		clones := make([]AutomationRecord, 0, len(autos))
		for _, a := range autos {
			clones = append(clones, UnpublishedClone(a, dstWorkspaceID))
			res.UnpublishedAutomation = append(res.UnpublishedAutomation, a.ID)
		}
		if len(clones) > 0 {
			if err := s.Automations.CloneRecords(ctx, clones); err != nil {
				return CloneResult{}, err
			}
		}
		res.AutomationCount = len(clones)
	}
	return res, nil
}

func remapLinks(v any, ids map[string]string) any {
	switch x := v.(type) {
	case string:
		if newID, ok := ids[x]; ok {
			return newID
		}
		return x
	case []any:
		out := make([]any, 0, len(x))
		for _, item := range x {
			out = append(out, remapLinks(item, ids))
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for k, item := range x {
			out[k] = remapLinks(item, ids)
		}
		return out
	default:
		return v
	}
}

func slugForTable(tables []data.Table, id string) string {
	for _, t := range tables {
		if t.ID == id {
			return t.Slug
		}
	}
	return ""
}
