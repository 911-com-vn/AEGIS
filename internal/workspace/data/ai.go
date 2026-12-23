package data

import (
	"context"
	"fmt"
	"time"

	"github.com/aegis/aegis/internal/auth"
)

// AITask is one deterministic-bound AI autofill invocation (tier:mini default).
type AITask struct {
	WorkspaceID string
	TableID     string
	RecordID    string
	FieldName   string
	Model       string
	Prompt      string
	Data        map[string]any
}

// AIRunner is the F17 W16 tiered inference seam. Implementations charge budget
// and never write records directly: the Dispatcher applies the result with
// skip_ai_fields=true to prevent update loops.
type AIRunner interface {
	Run(ctx context.Context, task AITask) (any, error)
}

// AITaskBudget is the subset of internal/budget.TaskBudget used for AI fields.
type AITaskBudget interface {
	TryCharge(ctx context.Context, taskID string, amount int) error
}

// ChangeSink receives db.record.* events from the outbox dispatcher.
type ChangeSink interface {
	OnDBChange(ctx context.Context, ev ChangeEvent) error
}

// SampleResult records one test-sample outcome.
type SampleResult struct {
	RecordID string `json:"record_id"`
	Value    any    `json:"value,omitempty"`
	Error    string `json:"error,omitempty"`
}

func aiTaskBudgetID(workspaceID, recordID string) string {
	return "tsk_ws:" + workspaceID + ":" + recordID
}

func (s *Service) getAIField(ctx context.Context, p auth.Principal, workspaceID, slug, fieldID string) (Table, Field, error) {
	t, err := s.GetTable(ctx, p, workspaceID, slug)
	if err != nil {
		return Table{}, Field{}, err
	}
	if err := authorize(p, workspaceID, t, true); err != nil {
		return Table{}, Field{}, err
	}
	fields, err := s.Store.ListFields(ctx, t.ID)
	if err != nil {
		return Table{}, Field{}, err
	}
	for _, f := range fields {
		if f.ID == fieldID {
			if f.FieldType != "ai_autofill" {
				return Table{}, Field{}, ErrInvalidInput
			}
			return t, Field{ID: f.ID, TableID: f.TableID, Name: f.Name, FieldType: f.FieldType,
				Config: NormalizeAIFieldConfig(f.Config), Required: f.Required}, nil
		}
	}
	return Table{}, Field{}, ErrFieldNotFound
}

// TestSample runs an ai_autofill field on at most 5 sample records without
// persisting generated values, and marks the field sample_verified on success.
func (s *Service) TestSample(ctx context.Context, p auth.Principal, workspaceID, slug, fieldID string, recordIDs []string, ai AIRunner, bud AITaskBudget) ([]SampleResult, error) {
	if len(recordIDs) > MaxTestSample {
		return nil, ErrSampleTooMany
	}
	t, f, err := s.getAIField(ctx, p, workspaceID, slug, fieldID)
	if err != nil {
		return nil, err
	}
	if ai == nil || bud == nil {
		return nil, ErrInvalidInput
	}
	results := []SampleResult{}
	for _, rid := range recordIDs {
		rec, err := s.Store.GetRecord(ctx, workspaceID, t.ID, rid)
		if err != nil {
			results = append(results, SampleResult{RecordID: rid, Error: ErrNotFound.Error()})
			continue
		}
		prompt := fmt.Sprintf("Fill field %s", f.Name)
		if v, ok := f.Config["ai_prompt"].(string); ok && v != "" {
			prompt = v
		}
		task := AITask{
			WorkspaceID: workspaceID, TableID: t.ID, RecordID: rid,
			FieldName: f.Name, Model: AIFieldModel(f), Prompt: prompt, Data: cloneMap(rec.Data),
		}
		if err := bud.TryCharge(ctx, aiTaskBudgetID(workspaceID, rid), 1); err != nil {
			results = append(results, SampleResult{RecordID: rid, Error: err.Error()})
			continue
		}
		val, err := ai.Run(ctx, task)
		if err != nil {
			results = append(results, SampleResult{RecordID: rid, Error: err.Error()})
			continue
		}
		results = append(results, SampleResult{RecordID: rid, Value: val})
	}
	success := 0
	for _, r := range results {
		if r.Error == "" {
			success++
		}
	}
	if success > 0 {
		cfg := cloneMap(f.Config)
		cfg["sample_verified"] = true
		if err := s.Store.UpdateFieldConfig(ctx, t.ID, f.ID, cfg); err != nil {
			return results, err
		}
	}
	return results, nil
}

// SetAIFieldAutoRun enables/disables automatic AI autofill. Enabling requires
// a successful test-sample first (F21-D8).
func (s *Service) SetAIFieldAutoRun(ctx context.Context, p auth.Principal, workspaceID, slug, fieldID string, enabled bool) (Field, error) {
	_, f, err := s.getAIField(ctx, p, workspaceID, slug, fieldID)
	if err != nil {
		return Field{}, err
	}
	cfg := cloneMap(f.Config)
	if enabled {
		ok, _ := cfg["sample_verified"].(bool)
		if !ok {
			return Field{}, ErrInvalidInput
		}
	}
	cfg["auto_run"] = enabled
	if err := s.Store.UpdateFieldConfig(ctx, f.TableID, f.ID, cfg); err != nil {
		return Field{}, err
	}
	f.Config = cfg
	return f, nil
}

// DispatchReport summarizes one outbox pass. AI/webhook errors are counted,
// never returned as a failure of the record write.
type DispatchReport struct {
	Processed   int
	Events      int
	AIFilled    int
	AIErrors    int
	SinkErrors  int
}

// Dispatcher drains ws_change_outbox after commit: dispatches db_change events
// to F19/webhooks and runs enabled ai_autofill fields with skip_ai_fields=true.
type Dispatcher struct {
	Store      Store
	Service    *Service
	AI         AIRunner
	Budget     AITaskBudget
	Sinks      []ChangeSink
	MaxPerTick int
	Now        func() time.Time
}

func (d *Dispatcher) clock() time.Time {
	if d.Now != nil {
		return d.Now().UTC()
	}
	return time.Now().UTC()
}

func changedKeys(row OutboxRow) map[string]bool {
	keys := map[string]bool{}
	for k := range row.NewData {
		keys[k] = true
	}
	for k := range row.PreviousData {
		keys[k] = true
	}
	return keys
}

func (d *Dispatcher) DispatchPending(ctx context.Context) (DispatchReport, error) {
	limit := d.MaxPerTick
	if limit <= 0 {
		limit = 100
	}
	rows, err := d.Store.PendingOutbox(ctx, limit)
	if err != nil {
		return DispatchReport{}, err
	}
	report := DispatchReport{}
	aiPrincipal := auth.Principal{
		ID: "agt_ai_autofill", Kind: auth.KindAgent,
		Workspaces: []string{},
	}
	for _, row := range rows {
		ev := row.ChangeEvent()
		for _, sink := range d.Sinks {
			if sink == nil {
				continue
			}
			if err := sink.OnDBChange(ctx, ev); err != nil {
				report.SinkErrors++
			} else {
				report.Events++
			}
		}
		if row.Op != "delete" && !row.SkipAIFields && d.AI != nil && d.Budget != nil {
			t, err := d.Store.GetTableByID(ctx, row.WorkspaceID, row.TableID)
			if err == nil {
				fields, ferr := d.Store.ListFields(ctx, t.ID)
				if ferr == nil {
					changed := changedKeys(row)
					aiPrincipal.Workspaces = []string{row.WorkspaceID}
					for _, f := range fields {
						if f.FieldType != "ai_autofill" || !AIFieldAutoRun(f) {
							continue
						}
						triggers := AIFieldTriggerFields(f)
						if !triggersMatch(triggers, changed) {
							continue
						}
						task := AITask{
							WorkspaceID: row.WorkspaceID, TableID: t.ID,
							RecordID: row.RecordID, FieldName: f.Name,
							Model: AIFieldModel(f), Prompt: stringConfig(f.Config, "ai_prompt"),
							Data: cloneMap(row.NewData),
						}
						if err := d.Budget.TryCharge(ctx, aiTaskBudgetID(row.WorkspaceID, row.RecordID), 1); err != nil {
							report.AIErrors++
							continue
						}
						val, err := d.AI.Run(ctx, task)
						if err != nil {
							report.AIErrors++
							continue
						}
						_, err = d.Service.UpdateRecord(ctx, aiPrincipal, row.WorkspaceID, t.Slug,
							row.RecordID, map[string]any{f.Name: val}, true)
						if err != nil {
							report.AIErrors++
						} else {
							report.AIFilled++
						}
					}
				}
			}
		}
		if err := d.Store.MarkOutboxProcessed(ctx, row.ID); err != nil {
			return report, err
		}
		report.Processed++
	}
	return report, nil
}

func triggersMatch(triggers []string, changed map[string]bool) bool {
	if len(triggers) == 0 {
		return true
	}
	for _, t := range triggers {
		if changed[t] {
			return true
		}
	}
	return false
}
