package workitem

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/factory/blueprint"
	"github.com/aegis/aegis/internal/factory/definition"
)

const (
	// ErrProviderQuota marks a run that ended because the usage limit of its
	// engine is used up. It is no attempt at the work.
	ErrProviderQuota = "provider_quota"
	// ReasonEngineQuota is why a stage waits.
	ReasonEngineQuota = "engine_quota"
	// ReasonQuotaGaveUp is why an item that waited too long asks a person.
	ReasonQuotaGaveUp = "engine_quota_wait_exceeded"

	// maxQuotaWait bounds one wait, and all waits of an item for one engine.
	maxQuotaWait = 8 * 24 * time.Hour
	// quotaRetryAfter is the wait when the provider names no time, and the most
	// that is added when the engine is still out after the time it named.
	quotaRetryAfter = time.Hour
	quotaLookEvery  = 10 * time.Minute

	quotaOutputKey = "_quota"
	pendingKey     = "pending"
)

// EngineReport is what one work item found out about an engine.
type EngineReport struct {
	WorkItemID, WorkspaceID, Engine string
	Until                           time.Time
	ResetKnown                      bool
	Message                         string
	Waits                           int
	Waited                          time.Duration
}

// EngineQuota remembers which engines are out. Its calls join the transaction
// of the work item.
type EngineQuota interface {
	Report(ctx context.Context, workItemID, engine string) (EngineReport, error)
	SaveReport(ctx context.Context, r EngineReport) error
	// OutUntil says until when an item may not use an engine, or the zero time:
	// by its own report, or by those of two items of the workspace. An empty
	// item asks for the workspace only.
	OutUntil(ctx context.Context, workspaceID, workItemID, engine string, now time.Time) (time.Time, error)
}

// EngineResolver is implemented by a WorkerResolver that can tell the engine of
// a stage without preparing a run.
type EngineResolver interface {
	EngineFor(ctx context.Context, req StageRequest) (string, error)
}

// QuotaOutput is the output of a run that ended with ErrProviderQuota.
func QuotaOutput(engine, resetsAt string) map[string]any {
	return map[string]any{quotaOutputKey: map[string]any{"engine": engine, "resets_at": resetsAt}}
}

// pendingDispatch is a run that has to wait. The item keeps it, so that it goes
// on exactly there instead of deciding again how it got there.
type pendingDispatch struct {
	Stage      string           `json:"stage"`
	DecisionID string           `json:"decision_id,omitempty"`
	Attempt    int              `json:"attempt"`
	Foreman    string           `json:"foreman,omitempty"` // set for a foreman turn
	Purpose    string           `json:"purpose,omitempty"`
	Gate       string           `json:"gate,omitempty"`
	Subject    string           `json:"subject,omitempty"`
	Candidates []blueprint.Edge `json:"candidates,omitempty"`
	// These are set while an engine is out. The tick leaves the item alone until
	// NextLook, which comes sooner than Until: an operator may have intervened.
	Engine   string     `json:"engine,omitempty"`
	Until    *time.Time `json:"until,omitempty"`
	NextLook *time.Time `json:"next_look,omitempty"`
}

func svcPending(wi WorkItem) *pendingDispatch {
	raw, ok := wi.Result[pendingKey]
	if !ok {
		return nil
	}
	b, err := json.Marshal(raw)
	var p pendingDispatch
	if err != nil || json.Unmarshal(b, &p) != nil || p.Stage == "" {
		return nil
	}
	return &p
}

// svcDefer keeps p for later. The item is told why only when that changes.
func (s *Service) svcDefer(ctx context.Context, wi *WorkItem, p pendingDispatch, hold map[string]any, actorID string) error {
	old := svcPending(*wi)
	told := old != nil && wi.Result["deferred"] == hold["reason"] &&
		(p.Until == nil && old.Until == nil || p.Until != nil && old.Until != nil && p.Until.Equal(*old.Until))
	if told && p.Until == nil {
		return nil
	}
	if p.Until != nil {
		look := s.cfg.Now().UTC().Add(quotaLookEvery)
		if p.Until.Before(look) {
			look = *p.Until
		}
		p.NextLook = &look
	}
	if wi.Result == nil {
		wi.Result = map[string]any{}
	}
	wi.Result["deferred"] = hold["reason"]
	wi.Result[pendingKey] = p
	if err := s.cfg.Store.Save(ctx, *wi); err != nil {
		return err
	}
	if told {
		return nil
	}
	hold["stage"] = p.Stage
	_, _ = s.svcAppendEvent(ctx, wi.ID, "work_item.deferred", "system", actorID, "", "", p.DecisionID, hold)
	return nil
}

func svcClearPending(wi *WorkItem) {
	if wi.Result == nil {
		wi.Result = map[string]any{}
	}
	delete(wi.Result, "deferred")
	delete(wi.Result, pendingKey)
}

// svcResumePending tries again to start the run that waits.
func (s *Service) svcResumePending(ctx context.Context, wi *WorkItem, p pendingDispatch, c *blueprint.Compiled, snap definition.Snapshot) error {
	if p.Foreman != "" {
		return s.svcDispatchForeman(ctx, wi, snap, p.Stage, p.Foreman, p.Purpose, p.Candidates, p.Gate, p.Subject, "system:foreman", p.Attempt)
	}
	st, ok := svcScope(c, *wi).Stages[p.Stage]
	if !ok {
		return fmt.Errorf("%w: stage %q", ErrUnknownStage, p.Stage)
	}
	return s.svcRunStage(ctx, wi, st, snap, p.DecisionID, "system:foreman", p.Attempt)
}

func (s *Service) svcEngineFor(ctx context.Context, wi WorkItem, snap definition.Snapshot, st blueprint.StageSpec, attempt int) string {
	r, ok := s.cfg.Resolver.(EngineResolver)
	if !ok {
		return ""
	}
	engine, err := r.EngineFor(ctx, StageRequest{
		WorkItem: wi, Snapshot: snap, StageName: st.Name, StageSpec: st, Attempt: attempt,
		TaskClass: st.TaskClass, ModelHint: svcBenchmarkModel(wi, st.Worker),
	})
	if err != nil {
		return "" // starting the run reports it better
	}
	return engine
}

// svcEngineHold says that the engine of a stage is out, or returns nil.
func (s *Service) svcEngineHold(ctx context.Context, wi WorkItem, snap definition.Snapshot, st blueprint.StageSpec, p *pendingDispatch) (map[string]any, error) {
	if s.cfg.Quota == nil {
		return nil, nil
	}
	engine := s.svcEngineFor(ctx, wi, snap, st, p.Attempt)
	until, err := s.cfg.Quota.OutUntil(ctx, wi.WorkspaceID, wi.ID, engine, s.cfg.Now())
	if err != nil || until.IsZero() {
		return nil, err
	}
	until = until.UTC()
	p.Engine, p.Until = engine, &until
	return map[string]any{"reason": ReasonEngineQuota, "engine": engine, "until": until.Format(time.RFC3339)}, nil
}

// svcWaitForQuota records that the engine of sr is out, and queues the same run
// again for when it is back.
func (s *Service) svcWaitForQuota(ctx context.Context, wi *WorkItem, sr StageRun, c *blueprint.Compiled, snap definition.Snapshot) error {
	info, _ := sr.OutputJSON[quotaOutputKey].(map[string]any)
	engine, _ := info["engine"].(string)
	r, err := s.cfg.Quota.Report(ctx, wi.ID, engine)
	if err != nil {
		return err
	}
	now := s.cfg.Now().UTC()
	r.WorkItemID, r.WorkspaceID, r.Engine, r.Message = wi.ID, wi.WorkspaceID, engine, cutText(sr.ErrorMessage, 300)
	r.Waits++
	r.Until, r.ResetKnown = now.Add(quotaRetryAfter), false
	resets, _ := info["resets_at"].(string)
	if at, perr := time.Parse(time.RFC3339, resets); perr == nil && at.After(now) && !at.After(now.Add(maxQuotaWait)) {
		r.Until, r.ResetKnown = at.UTC(), true
	}
	if r.Waits > 1 { // still out after a wait: never sooner than this
		if floor := now.Add(min(quotaRetryAfter, time.Minute<<min(r.Waits-2, 6))); r.Until.Before(floor) {
			r.Until = floor
		}
	}
	r.Waited += r.Until.Sub(now)
	wi.ActiveStageRunID = ""
	if _, err := s.svcAppendEvent(ctx, wi.ID, "stage.failed", "foreman", "system:foreman", sr.ID, "", "", map[string]any{
		"stage_run_id": sr.ID, "run_id": sr.RunID, "error_code": sr.ErrorCode, "error_message": sr.ErrorMessage, "engine": engine,
	}); err != nil {
		return err
	}
	s.svcAudit(ctx, *wi, "system:foreman", "stage.failed", sr.RunID, "failed", sr.ErrorCode)
	if r.Waited > maxQuotaWait {
		waited := r.Waited - r.Until.Sub(now)
		// Whoever sends the item on again gives it a new allowance.
		r.Until, r.Waits, r.Waited = now, 0, 0
		if err := s.cfg.Quota.SaveReport(ctx, r); err != nil {
			return err
		}
		return s.svcTransition(ctx, wi, "", StateAwaitingHuman, ReasonQuotaGaveUp, sr.Stage, "", "system", "system:foreman", map[string]any{
			"stage_run_id": sr.ID, "engine": engine, "waited_hours": int(waited.Hours()), "message": r.Message,
		})
	}
	if err := s.cfg.Quota.SaveReport(ctx, r); err != nil {
		return err
	}
	if sr.Kind == KindForemanTurn {
		_, candidates, gate, err := s.svcTurnContext(ctx, sr, *wi, svcScope(c, *wi))
		if err != nil {
			return err
		}
		return s.svcDispatchForeman(ctx, wi, snap, sr.Stage, sr.Worker, strings.SplitN(sr.Purpose, ":", 2)[0], candidates, gate, sr.SubjectStageRunID, "system:foreman", sr.Attempt)
	}
	st, ok := svcScope(c, *wi).Stages[sr.Stage]
	if !ok {
		return fmt.Errorf("%w: stage %q", ErrBlueprintInvalid, sr.Stage)
	}
	return s.svcRunStage(ctx, wi, st, snap, "", "system:foreman", sr.Attempt)
}

// svcAttempts leaves out the runs that ended for lack of quota, and the
// branches of a tournament: the tournament stands for the round.
func svcAttempts(runs []StageRun) []StageRun {
	return slices.DeleteFunc(slices.Clone(runs), func(r StageRun) bool {
		return r.ErrorCode == ErrProviderQuota || r.Purpose == PurposeTournamentAttempt
	})
}

// StartHold says why new work for a factory would only wait: the engine of its
// first stage is out for the workspace. It returns "" when work may start.
func (s *Service) StartHold(ctx context.Context, factoryID, startStage string) string {
	if s.cfg.Quota == nil {
		return ""
	}
	snap, err := s.cfg.Store.ActiveDefinition(ctx, factoryID)
	if err != nil {
		return ""
	}
	sc, err := blueprint.Compile(snap)
	if err != nil {
		return ""
	}
	st, found := sc.Stages[startStage]
	if !found && len(sc.Start) == 1 && sc.Start[0].When == "" {
		st, found = sc.Stages[sc.Start[0].Target]
	}
	for found && st.IsGroup && st.Scope != nil {
		sc = st.Scope
		if found = len(sc.Start) == 1 && sc.Start[0].When == ""; found {
			st, found = sc.Stages[sc.Start[0].Target]
		}
	}
	if !found { // a foreman turn picks the first stage
		st = blueprint.StageSpec{Name: PurposeEntry, Worker: sc.Worker}
	}
	engine := s.svcEngineFor(ctx, WorkItem{FactoryID: factoryID, WorkspaceID: snap.WorkspaceID, DefinitionSnapshotID: snap.ID}, snap, st, 1)
	if engine == "" {
		return ""
	}
	until, err := s.cfg.Quota.OutUntil(ctx, snap.WorkspaceID, "", engine, s.cfg.Now())
	if err != nil {
		log.Printf("workitem: quota of %s: %v", engine, err)
		return ""
	}
	if until.IsZero() {
		return ""
	}
	return fmt.Sprintf("%s is out of quota until %s", engine, until.UTC().Format(time.RFC3339))
}

// quotaProbeStore is an optional extension of EngineQuota that lets Tick()
// probe engines whose reset time was unknown (reset_known = false) and clear
// their cooldown early once recovered.
type quotaProbeStore interface {
	HasUnknownReset(ctx context.Context, workspaceID, engine string, now time.Time) (bool, error)
	Clear(ctx context.Context, workspaceID, engine string) (bool, error)
}

// svcProbeUnknownQuota runs at most one lightweight probe per (workspace, engine)
// per tick when a deferred item's NextLook (every 10m) is due and the outage has
// reset_known=false. On success it clears the workspace cooldown so the current
// tick immediately resumes all waiting items.
func (s *Service) svcProbeUnknownQuota(ctx context.Context, items []WorkItem) {
	if s.cfg.Quota == nil || s.cfg.QuotaProbe == nil {
		return
	}
	store, ok := s.cfg.Quota.(quotaProbeStore)
	if !ok {
		return
	}
	now := s.cfg.Now().UTC()
	seen := map[string]struct{}{}
	for _, wi := range items {
		if wi.Result["deferred"] != ReasonEngineQuota {
			continue
		}
		p := svcPending(wi)
		if p == nil || p.Engine == "" || p.NextLook == nil || now.Before(*p.NextLook) {
			continue
		}
		key := wi.WorkspaceID + "\x00" + p.Engine
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		unknown, err := store.HasUnknownReset(ctx, wi.WorkspaceID, p.Engine, now)
		if err != nil || !unknown {
			continue
		}
		pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		recovered := s.cfg.QuotaProbe(pctx, wi.WorkspaceID, p.Engine)
		cancel()
		if !recovered {
			continue
		}
		if cleared, err := store.Clear(ctx, wi.WorkspaceID, p.Engine); err != nil {
			log.Printf("workitem: quota probe clear %s/%s: %v", wi.WorkspaceID, p.Engine, err)
		} else if cleared {
			log.Printf("workitem: quota probe succeeded for %s in %s; cleared unknown-reset cooldown", p.Engine, wi.WorkspaceID)
		}
	}
}

func cutText(s string, limit int) string {
	if len(s) > limit {
		s = s[:limit]
	}
	return strings.ToValidUTF8(s, "")
}
