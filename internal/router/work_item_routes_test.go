// router test file for F16 (design section 12).
//
// The in-memory fakes are shared with the work item service test.
package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/queue"
	"github.com/gofiber/fiber/v3"
)

// ---- in-memory fakes ----------------------------------------------------

// wifStore is an in-memory Store.
type wifStore struct {
	claims    *workitem.BranchClaimRegistry
	mu        sync.Mutex
	factories map[string]definition.Factory
	snapshots map[string]definition.Snapshot
	items     map[string]workitem.WorkItem
	idem      map[string]string
	runs      map[string]workitem.StageRun
	runOrder  []string
	events    map[string][]workitem.Event
	messages  map[string][]workitem.Message
	gates     map[string]workitem.GateDecision
	gateOrder []string
	evidence  map[string]workitem.Evidence
	seq       int64
	msgID     int64
}

func newWIFStore() *wifStore {
	return &wifStore{
		factories: map[string]definition.Factory{},
		snapshots: map[string]definition.Snapshot{},
		items:     map[string]workitem.WorkItem{},
		idem:      map[string]string{},
		runs:      map[string]workitem.StageRun{},
		events:    map[string][]workitem.Event{},
		messages:  map[string][]workitem.Message{},
		gates:     map[string]workitem.GateDecision{},
		evidence:  map[string]workitem.Evidence{},
	}
}

func (s *wifStore) addFactory(f definition.Factory) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.factories[f.ID] = f
}

func (s *wifStore) addSnapshot(snap definition.Snapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snapshots[snap.ID] = snap
}

func (s *wifStore) Snapshot(_ context.Context, id string) (definition.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap, ok := s.snapshots[id]
	if !ok {
		return definition.Snapshot{}, workitem.ErrNotFound
	}
	return snap, nil
}

func (s *wifStore) ActiveDefinition(_ context.Context, factoryID string) (definition.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.factories[factoryID]
	if !ok {
		return definition.Snapshot{}, workitem.ErrNotFound
	}
	snap, ok := s.snapshots[f.DefinitionID]
	if !ok {
		return definition.Snapshot{}, workitem.ErrNotFound
	}
	return snap, nil
}

func (s *wifStore) CreateIdempotent(_ context.Context, wi workitem.WorkItem) (workitem.WorkItem, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if wi.IdempotencyKey != "" {
		if id, ok := s.idem[wi.IdempotencyKey]; ok {
			return s.items[id], true, nil
		}
		s.idem[wi.IdempotencyKey] = wi.ID
	}
	s.items[wi.ID] = wi
	return wi, false, nil
}

func (s *wifStore) Get(_ context.Context, id string) (workitem.WorkItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	wi, ok := s.items[id]
	if !ok {
		return workitem.WorkItem{}, workitem.ErrNotFound
	}
	return wi, nil
}

func (s *wifStore) List(_ context.Context, factoryID, state, source, _ string, limit int) ([]workitem.WorkItem, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []workitem.WorkItem{}
	for _, wi := range s.items {
		if factoryID != "" && wi.FactoryID != factoryID {
			continue
		}
		if state != "" && wi.State != state {
			continue
		}
		if source != "" && wi.Source != source {
			continue
		}
		out = append(out, wi)
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, "", nil
}

func (s *wifStore) Lock(_ context.Context, id string) (workitem.WorkItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	wi, ok := s.items[id]
	if !ok {
		return workitem.WorkItem{}, workitem.ErrNotFound
	}
	return wi, nil
}

func (s *wifStore) Save(_ context.Context, wi workitem.WorkItem) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	wi.StateVersion++
	s.items[wi.ID] = wi
	return nil
}

func (s *wifStore) CreateStageRun(_ context.Context, sr workitem.StageRun) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runs[sr.ID] = sr
	s.runOrder = append(s.runOrder, sr.ID)
	return nil
}

func (s *wifStore) GetStageRun(_ context.Context, id string) (workitem.StageRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sr, ok := s.runs[id]
	if !ok {
		return workitem.StageRun{}, workitem.ErrNotFound
	}
	return sr, nil
}

func (s *wifStore) ActiveStageRun(_ context.Context, wiID string) (*workitem.StageRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.runOrder) - 1; i >= 0; i-- {
		sr := s.runs[s.runOrder[i]]
		if sr.WorkItemID != wiID {
			continue
		}
		if sr.State == "queued" || sr.State == "running" {
			out := sr
			return &out, nil
		}
	}
	return nil, nil
}

func (s *wifStore) MarkStageRunRunning(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sr, ok := s.runs[id]; ok && sr.State == "queued" {
		sr.State = "running"
		s.runs[id] = sr
	}
	return nil
}

func (s *wifStore) ClaimStageRunTerminal(_ context.Context, id, state, outputText string, outputJSON map[string]any, errCode, errMsg string) (*workitem.StageRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sr, ok := s.runs[id]
	if !ok {
		return nil, workitem.ErrNotFound
	}
	if sr.State != "queued" && sr.State != "running" {
		return nil, nil
	}
	sr.State = state
	sr.OutputText = outputText
	sr.OutputJSON = outputJSON
	sr.ErrorCode = errCode
	sr.ErrorMessage = errMsg
	s.runs[id] = sr
	out := sr
	return &out, nil
}

func (s *wifStore) ListStageRuns(_ context.Context, wiID string) ([]workitem.StageRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []workitem.StageRun
	for _, id := range s.runOrder {
		if r := s.runs[id]; r.WorkItemID == wiID {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *wifStore) ClaimBranch(_ context.Context, repo, branch, wiID string) error {
	if s.claims == nil {
		s.claims = workitem.NewBranchClaimRegistry()
	}
	return s.claims.Claim(repo, branch, wiID)
}

func (s *wifStore) ReleaseBranches(_ context.Context, wiID string) error {
	if s.claims != nil {
		s.claims.ReleaseAll(wiID)
	}
	return nil
}

func (s *wifStore) StageRunCount(_ context.Context, wiID string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, id := range s.runOrder {
		if s.runs[id].WorkItemID == wiID {
			n++
		}
	}
	return n, nil
}

func (s *wifStore) AppendEvent(ctx context.Context, ev workitem.Event) (workitem.Event, error) {
	wiID := workitem.WorkItemIDFromContext(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	ev.Seq = s.seq
	s.events[wiID] = append(s.events[wiID], ev)
	return ev, nil
}

func (s *wifStore) ListEvents(_ context.Context, wiID string, afterSeq int64, limit int, typ string) ([]workitem.Event, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []workitem.Event{}
	var last int64
	for _, ev := range s.events[wiID] {
		if ev.Seq <= afterSeq {
			continue
		}
		if typ != "" && ev.Type != typ {
			continue
		}
		out = append(out, ev)
		last = ev.Seq
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, last, nil
}

func (s *wifStore) AppendMessage(_ context.Context, m workitem.Message) (workitem.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.msgID++
	m.ID = s.msgID
	s.messages[m.WorkItemID] = append(s.messages[m.WorkItemID], m)
	return m, nil
}

func (s *wifStore) ListMessages(_ context.Context, wiID string, afterID int64, limit int) ([]workitem.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []workitem.Message{}
	for _, m := range s.messages[wiID] {
		if m.ID <= afterID {
			continue
		}
		out = append(out, m)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *wifStore) CreateGateDecision(_ context.Context, gd workitem.GateDecision) (workitem.GateDecision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gates[gd.ID] = gd
	s.gateOrder = append(s.gateOrder, gd.ID)
	return gd, nil
}

func (s *wifStore) GetGateDecision(_ context.Context, id string) (workitem.GateDecision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	gd, ok := s.gates[id]
	if !ok {
		return workitem.GateDecision{}, workitem.ErrNotFound
	}
	return gd, nil
}

func (s *wifStore) LatestGateDecision(_ context.Context, stageRunID, gate string) (*workitem.GateDecision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var latest *workitem.GateDecision
	for _, id := range s.gateOrder {
		gd := s.gates[id]
		if gd.StageRunID != stageRunID {
			continue
		}
		if gate != "" && gd.Gate != gate {
			continue
		}
		if latest == nil || gd.Attempt >= latest.Attempt {
			out := gd
			latest = &out
		}
	}
	return latest, nil
}

func (s *wifStore) ClaimGateDecision(_ context.Context, id, decision, decidedBy, reason string) (*workitem.GateDecision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	gd, ok := s.gates[id]
	if !ok {
		return nil, workitem.ErrNotFound
	}
	if gd.Decision != workitem.DecisionPending {
		return nil, nil
	}
	gd.Decision = decision
	gd.DecidedBy = decidedBy
	gd.Reason = reason
	s.gates[id] = gd
	out := gd
	return &out, nil
}

func (s *wifStore) OpenGates(_ context.Context, wiID string) ([]workitem.GateDecision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []workitem.GateDecision{}
	for _, id := range s.gateOrder {
		gd := s.gates[id]
		if gd.WorkItemID != wiID || gd.Decision != workitem.DecisionPending {
			continue
		}
		out = append(out, gd)
	}
	return out, nil
}

func (s *wifStore) CancelPendingGates(_ context.Context, wiID string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := []string{}
	for _, id := range s.gateOrder {
		gd := s.gates[id]
		if gd.WorkItemID != wiID || gd.Decision != workitem.DecisionPending {
			continue
		}
		gd.Decision = workitem.DecisionCancelled
		s.gates[id] = gd
		ids = append(ids, gd.ID)
	}
	return ids, nil
}

func (s *wifStore) CreateEvidence(_ context.Context, e workitem.Evidence) (workitem.Evidence, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.evidence[e.ID] = e
	return e, nil
}

func (s *wifStore) GetEvidence(_ context.Context, id string) (workitem.Evidence, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.evidence[id]
	if !ok {
		return workitem.Evidence{}, workitem.ErrNotFound
	}
	return e, nil
}

func (s *wifStore) TickCandidates(_ context.Context, limit int) ([]workitem.WorkItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []workitem.WorkItem{}
	for _, wi := range s.items {
		switch wi.State {
		case workitem.StateQueued, workitem.StateRunning, workitem.StateAwaitingGate, workitem.StateBlocked:
			out = append(out, wi)
		}
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

// runsFor returns every stage run of one work item, in creation order.
func (s *wifStore) runsFor(wiID string) []workitem.StageRun {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []workitem.StageRun{}
	for _, id := range s.runOrder {
		sr := s.runs[id]
		if sr.WorkItemID == wiID {
			out = append(out, sr)
		}
	}
	return out
}

// eventsFor returns the timeline events of one work item.
func (s *wifStore) eventsFor(wiID string) []workitem.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]workitem.Event{}, s.events[wiID]...)
}

// evidenceList returns every stored evidence record.
func (s *wifStore) evidenceList() []workitem.Evidence {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []workitem.Evidence{}
	for _, e := range s.evidence {
		out = append(out, e)
	}
	return out
}

// wifFactoryReader resolves factory ownership (FactoryReader).
type wifFactoryReader struct {
	store *wifStore
}

func (r *wifFactoryReader) GetFactory(_ context.Context, id string) (definition.Factory, error) {
	r.store.mu.Lock()
	defer r.store.mu.Unlock()
	f, ok := r.store.factories[id]
	if !ok {
		return definition.Factory{}, workitem.ErrNotFound
	}
	return f, nil
}

// wifEnqueuer records every dispatch (F16-L1: one single dispatch path).
type wifEnqueuer struct {
	mu    sync.Mutex
	tasks []queue.DispatchTask
}

func (e *wifEnqueuer) Enqueue(_ context.Context, t queue.DispatchTask) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.tasks = append(e.tasks, t)
	return t.RunID, nil
}

func (e *wifEnqueuer) recorded() []queue.DispatchTask {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]queue.DispatchTask{}, e.tasks...)
}

// wifApprovals is the F5 approval broker surface used by the gate.
type wifApprovals struct {
	mu    sync.Mutex
	items map[string]capability.Approval
	order []string
}

func newWIFApprovals() *wifApprovals {
	return &wifApprovals{items: map[string]capability.Approval{}}
}

func (a *wifApprovals) Create(_ context.Context, ap capability.Approval) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.items[ap.ID] = ap
	a.order = append(a.order, ap.ID)
	return nil
}

func (a *wifApprovals) Get(_ context.Context, id string) (capability.Approval, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	ap, ok := a.items[id]
	if !ok {
		return capability.Approval{}, workitem.ErrNotFound
	}
	return ap, nil
}

// decide moves one approval into a terminal state, like the F5 broker does.
func (a *wifApprovals) decide(id string, state capability.ApprovalState, by, reason string) capability.Approval {
	a.mu.Lock()
	defer a.mu.Unlock()
	ap := a.items[id]
	ap.State = state
	ap.DecisionBy = by
	ap.DecisionReason = reason
	ap.DecisionAt = time.Now()
	a.items[id] = ap
	return ap
}

func (a *wifApprovals) all() []capability.Approval {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]capability.Approval, 0, len(a.order))
	for _, id := range a.order {
		out = append(out, a.items[id])
	}
	return out
}

// wifBudget is the narrow TaskBudget surface (SetLimit/Spent).
type wifBudget struct {
	mu     sync.Mutex
	limits map[string]int
	spent  map[string]int
}

func newWIFBudget() *wifBudget {
	return &wifBudget{limits: map[string]int{}, spent: map[string]int{}}
}

func (b *wifBudget) SetLimit(taskID string, limit int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.limits[taskID] = limit
}

func (b *wifBudget) Spent(taskID string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.spent[taskID]
}

func (b *wifBudget) charge(taskID string, amount int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.spent[taskID] += amount
}

// wifLedger records the audit events (F16-L2).
type wifLedger struct {
	mu     sync.Mutex
	events []audit.Event
}

func (l *wifLedger) Append(_ context.Context, ev audit.Event) (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, ev)
	return int64(len(l.events)), nil
}

func (l *wifLedger) Replay(_ context.Context, _ int64, _ int) ([]audit.Event, error) {
	return nil, nil
}

func (l *wifLedger) ReplayChain(_ context.Context, _ int64, _ int) ([]audit.ChainRow, error) {
	return nil, nil
}

func (l *wifLedger) Close() error { return nil }

func (l *wifLedger) actions() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]string, 0, len(l.events))
	for _, ev := range l.events {
		out = append(out, ev.Action)
	}
	return out
}

// ---- fixtures -----------------------------------------------------------

const (
	wifFactoryID  = "fac_0123456789ABCDEFGHJKMNPQRS"
	wifSnapshotID = "fdef_0123456789ABCDEFGHJKMNPQRS"
	wifWorkspace  = "ws-acme"
)

// wifBlueprintFiles returns a two stage OFS tree with one gate on the second
// stage (design §4.3, §5.4).
func wifBlueprintFiles() map[string]string {
	return map[string]string{
		"factory.yaml": `schemaVersion: "0.2.0"
name: Fixture factory
description: Two stages and one gate.
repositories:
  - owner: acme
    name: demo-app
workerDefaults:
  model: demo-model
x-aegis:
  budget:
    maxUsdPerTask: 5.0
blueprint:
  worker: foreman
  start:
    to: spec
  stages:
    spec:
      worker: foreman
      prompt: Write the specification.
      to: implement
    implement:
      worker: impl
      prompt: Implement the specification.
      gates:
        review_gate:
          prompt: Approve the implementation?
          outputs: approved, changes_requested
      to: end
`,
		"workers/foreman/worker.md": "---" + "\n" + "workerRole: foreman" + "\n" + "---" + "\n" + "\n" + "You are the foreman." + "\n",
		"workers/impl/worker.md":    "---" + "\n" + "workerRole: custom" + "\n" + "---" + "\n" + "\n" + "You are the implementer." + "\n",
	}
}

// wifConditionalFiles returns a tree whose first stage has two conditional
// edges, so the transition needs a foreman turn (design §5.5).
func wifConditionalFiles() map[string]string {
	return map[string]string{
		"factory.yaml": `schemaVersion: "0.2.0"
name: Conditional factory
repositories:
  - owner: acme
    name: demo-app
workerDefaults:
  model: demo-model
x-aegis:
  budget:
    maxUsdPerTask: 5.0
blueprint:
  worker: foreman
  start:
    to: spec
  stages:
    spec:
      worker: foreman
      prompt: Write the specification.
      to:
        - stage: implement
          when: needs implementation
        - stage: review
          when: looks good already
    implement:
      worker: impl
      prompt: Implement the specification.
      to: end
    review:
      worker: impl
      prompt: Review the specification.
      to: end
`,
		"workers/foreman/worker.md": "---" + "\n" + "workerRole: foreman" + "\n" + "---" + "\n" + "\n" + "You are the foreman." + "\n",
		"workers/impl/worker.md":    "---" + "\n" + "workerRole: custom" + "\n" + "---" + "\n" + "\n" + "You are the implementer." + "\n",
	}
}

// wifSnapshot builds an immutable snapshot from a file map.
func wifSnapshot(id string, files map[string]string) definition.Snapshot {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sortStrings(paths)
	out := make([]definition.File, 0, len(paths))
	for _, p := range paths {
		out = append(out, definition.File{Path: p, Content: files[p]})
	}
	return definition.Snapshot{ID: id, FactoryID: wifFactoryID, WorkspaceID: wifWorkspace, SHA256: strings.Repeat("a", 64), SchemaVersion: "0.2.0", Files: out}
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j-1] > s[j]; j-- {
			s[j-1], s[j] = s[j], s[j-1]
		}
	}
}

// wifHarness bundles the service and every fake.
type wifHarness struct {
	svc       *workitem.Service
	store     *wifStore
	enqueuer  *wifEnqueuer
	approvals *wifApprovals
	budget    *wifBudget
	ledger    *wifLedger
	wi        workitem.WorkItem
}

// wifNewHarness wires the service on top of the in-memory fakes.
func wifNewHarness(t *testing.T, files map[string]string) *wifHarness {
	t.Helper()
	store := newWIFStore()
	store.addFactory(definition.Factory{
		ID: wifFactoryID, WorkspaceID: wifWorkspace, Name: "Fixture factory",
		Alias: "fixture-factory", Source: "managed", SyncMode: "manual",
		DefinitionID: wifSnapshotID, CreatedBy: "usr_alice",
	})
	store.addSnapshot(wifSnapshot(wifSnapshotID, files))
	enqueuer := &wifEnqueuer{}
	approvals := newWIFApprovals()
	budget := newWIFBudget()
	ledger := &wifLedger{}
	svc := workitem.NewService(workitem.Config{
		Store:     store,
		Factory:   &wifFactoryReader{store: store},
		Enqueuer:  enqueuer,
		Budget:    budget,
		Approvals: approvals,
		Ledger:    ledger,
		Now:       func() time.Time { return time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC) },
	})
	wi, _, err := svc.Create(context.Background(), workitem.CreateInput{
		FactoryID: wifFactoryID, Title: "Ship the demo", Body: "Please build it.",
		IdempotencyKey: "key-1", BudgetUSD: 5.0,
		CreatedBy: "usr_alice", ActorType: "human",
	})
	if err != nil {
		t.Fatalf("create work item: %v", err)
	}
	return &wifHarness{svc: svc, store: store, enqueuer: enqueuer, approvals: approvals, budget: budget, ledger: ledger, wi: wi}
}

// wifDecision renders a fenced aegis-decision block.
func wifDecision(body string) string {
	return "```aegis-decision\n" + body + "\n```\n"
}

// wifHasEvent reports whether the timeline holds an event of the given type.
func wifHasEvent(events []workitem.Event, typ string) bool {
	for _, ev := range events {
		if ev.Type == typ {
			return true
		}
	}
	return false
}

// wifContains reports whether the slice holds the given value.
func wifContains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// ---- router helpers -----------------------------------------------------

// wifRouterService wires the F16 service on the in-memory fakes without
// creating a work item.
func wifRouterService(t *testing.T, files map[string]string) (*workitem.Service, *wifStore) {
	t.Helper()
	store := newWIFStore()
	store.addFactory(definition.Factory{
		ID: wifFactoryID, WorkspaceID: wifWorkspace, Name: "Fixture factory",
		Alias: "fixture-factory", Source: "managed", SyncMode: "manual",
		DefinitionID: wifSnapshotID, CreatedBy: "usr_alice",
	})
	store.addSnapshot(wifSnapshot(wifSnapshotID, files))
	svc := workitem.NewService(workitem.Config{
		Store:     store,
		Factory:   &wifFactoryReader{store: store},
		Enqueuer:  &wifEnqueuer{},
		Budget:    newWIFBudget(),
		Approvals: newWIFApprovals(),
		Ledger:    &wifLedger{},
	})
	return svc, store
}

// wifRouterApp mounts the F16 routes and the MCP tools.
func wifRouterApp(t *testing.T, svc *workitem.Service, gate *PolicyGate) (*fiber.App, *auth.MockProvider) {
	t.Helper()
	idp := auth.NewMockProvider([]byte("f16-test-secret-key-32-bytes!!"), "test-issuer", "aegis-test")
	app := fiber.New()
	RegisterWorkItemRoutes(NewAPIGroup(app, idp, audit.NoopLedger{}), svc, nil)
	reg := NewMCPRegistry()
	RegisterWorkItemMCPTools(reg, svc)
	RegisterMCPToolRoutesWithPolicy(app, idp, reg, gate)
	return app, idp
}

// wifRequest performs one HTTP request against the app.
func wifRequest(t *testing.T, app *fiber.App, method, path, token string, body any) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = strings.NewReader(string(b))
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, raw
}

// wifErrorCode reads the {"error": "..."} code of a REST error body.
func wifErrorCode(t *testing.T, raw []byte) string {
	t.Helper()
	var out struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return ""
	}
	return out.Error
}

// wifToken issues a signed bearer token.
func wifToken(t *testing.T, idp *auth.MockProvider, p auth.Principal) string {
	t.Helper()
	tok, err := idp.Issue(p)
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	return tok
}

// wifApprovalStore is the in-memory approval store of the policy gate.
type wifApprovalStore struct {
	mu    sync.Mutex
	items map[string]capability.Approval
}

func newWIFApprovalStore() *wifApprovalStore {
	return &wifApprovalStore{items: map[string]capability.Approval{}}
}

func (s *wifApprovalStore) Create(_ context.Context, a capability.Approval) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[a.ID] = a
	return nil
}

func (s *wifApprovalStore) Get(_ context.Context, id string) (capability.Approval, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.items[id]
	if !ok {
		return capability.Approval{}, errors.New("approval not found")
	}
	return a, nil
}

func (s *wifApprovalStore) List(_ context.Context, _ capability.ApprovalState, _ string) ([]capability.Approval, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []capability.Approval{}
	for _, a := range s.items {
		out = append(out, a)
	}
	return out, nil
}

func (s *wifApprovalStore) Update(_ context.Context, a capability.Approval) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[a.ID] = a
	return nil
}

// ---- router tests -------------------------------------------------------

// TestWorkItemRoutesRequireBearer proves every F16 route is behind the bearer
// gate (R1).
func TestWorkItemRoutesRequireBearer(t *testing.T) {
	svc, _ := wifRouterService(t, wifBlueprintFiles())
	app, _ := wifRouterApp(t, svc, nil)

	const wiID = "wi_0123456789ABCDEFGHJKMNPQRS"
	cases := []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/v1/factories/" + wifFactoryID + "/work-items"},
		{http.MethodGet, "/api/v1/factories/" + wifFactoryID + "/work-items"},
		{http.MethodGet, "/api/v1/work-items/" + wiID},
		{http.MethodGet, "/api/v1/work-items/" + wiID + "/events"},
		{http.MethodGet, "/api/v1/work-items/" + wiID + "/messages"},
		{http.MethodPost, "/api/v1/work-items/" + wiID + "/followups"},
		{http.MethodPost, "/api/v1/work-items/" + wiID + "/cancel"},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			status, body := wifRequest(t, app, tc.method, tc.path, "", map[string]any{})
			if status != http.StatusUnauthorized {
				t.Errorf("status = %d, want 401 (body=%s)", status, string(body))
			}
		})
	}
}

// TestWorkItemRoutesCrossWorkspaceIs404 proves a principal without workspace
// access cannot read the work item (design §7).
func TestWorkItemRoutesCrossWorkspaceIs404(t *testing.T) {
	svc, _ := wifRouterService(t, wifBlueprintFiles())
	app, idp := wifRouterApp(t, svc, nil)

	wi, _, err := svc.Create(context.Background(), workitem.CreateInput{
		FactoryID: wifFactoryID, Title: "Ship the demo", Body: "Please build it.",
		BudgetUSD: 5.0, CreatedBy: "usr_alice",
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	token := wifToken(t, idp, auth.Principal{ID: "usr_bob", Kind: auth.KindHuman, Workspaces: []string{"ws-other"}})
	status, body := wifRequest(t, app, http.MethodGet, "/api/v1/work-items/"+wi.ID, token, nil)
	if status != http.StatusNotFound {
		t.Errorf("status = %d, want 404 (body=%s)", status, string(body))
	}
	if code := wifErrorCode(t, body); code != "work_item_not_found" {
		t.Errorf("error code = %q, want work_item_not_found", code)
	}
}

// TestWorkItemRoutesCreateAndIdempotentReplay proves the create route returns
// 201 and replays an idempotent key with 200 (design §7.2).
func TestWorkItemRoutesCreateAndIdempotentReplay(t *testing.T) {
	svc, _ := wifRouterService(t, wifBlueprintFiles())
	app, idp := wifRouterApp(t, svc, nil)
	token := wifToken(t, idp, auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{wifWorkspace}})

	body := map[string]any{
		"factory_id": wifFactoryID, "title": "Ship the demo", "body": "Please build it.",
		"budget_usd": 5.0, "idempotency_key": "route-key-1",
	}
	status, raw := wifRequest(t, app, http.MethodPost, "/api/v1/factories/"+wifFactoryID+"/work-items", token, body)
	if status != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (body=%s)", status, string(raw))
	}
	var created struct {
		ID        string `json:"id"`
		State     string `json:"state"`
		Workspace string `json:"workspace_id"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatalf("decode: %v (body=%s)", err, string(raw))
	}
	if created.ID == "" || created.State != workitem.StateQueued {
		t.Errorf("created = %s, want an id and the queued state", string(raw))
	}

	// The same idempotency key replays the same work item with 200.
	status, raw = wifRequest(t, app, http.MethodPost, "/api/v1/factories/"+wifFactoryID+"/work-items", token, body)
	if status != http.StatusOK {
		t.Fatalf("replay status = %d, want 200 (body=%s)", status, string(raw))
	}
	var replay struct {
		ID     string `json:"id"`
		Replay bool   `json:"idempotent_replay"`
	}
	if err := json.Unmarshal(raw, &replay); err != nil {
		t.Fatalf("decode replay: %v", err)
	}
	if replay.ID != created.ID {
		t.Errorf("replay id = %q, want %q", replay.ID, created.ID)
	}
	if !replay.Replay {
		t.Error("the replay is not marked as idempotent_replay")
	}
}

// TestWorkItemRoutesInvalidRequestAndConflict proves the 400 and 409 rows of
// the error matrix (design §11).
func TestWorkItemRoutesInvalidRequestAndConflict(t *testing.T) {
	svc, _ := wifRouterService(t, wifBlueprintFiles())
	app, idp := wifRouterApp(t, svc, nil)
	token := wifToken(t, idp, auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{wifWorkspace}})

	status, raw := wifRequest(t, app, http.MethodPost, "/api/v1/factories/"+wifFactoryID+"/work-items", token,
		map[string]any{"factory_id": wifFactoryID, "body": "no title"})
	if status != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 (body=%s)", status, string(raw))
	}
	if code := wifErrorCode(t, raw); code != "invalid_request" {
		t.Errorf("error code = %q, want invalid_request", code)
	}

	wi, _, err := svc.Create(context.Background(), workitem.CreateInput{
		FactoryID: wifFactoryID, Title: "Ship the demo", Body: "Please build it.",
		BudgetUSD: 5.0, CreatedBy: "usr_alice",
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, _, _, err := svc.Cancel(context.Background(), wi.ID, "stop", "usr_alice"); err != nil {
		t.Fatalf("cancel: %v", err)
	}

	status, raw = wifRequest(t, app, http.MethodPost, "/api/v1/work-items/"+wi.ID+"/followups", token,
		map[string]any{"body": "more please"})
	if status != http.StatusConflict {
		t.Errorf("status = %d, want 409 (body=%s)", status, string(raw))
	}
	if code := wifErrorCode(t, raw); code != "work_item_closed" {
		t.Errorf("error code = %q, want work_item_closed", code)
	}
}

// TestWorkItemRoutesEventsAndMessages proves the after_seq and after_id
// cursors of the read endpoints.
func TestWorkItemRoutesEventsAndMessages(t *testing.T) {
	svc, _ := wifRouterService(t, wifBlueprintFiles())
	app, idp := wifRouterApp(t, svc, nil)
	token := wifToken(t, idp, auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{wifWorkspace}})

	wi, _, err := svc.Create(context.Background(), workitem.CreateInput{
		FactoryID: wifFactoryID, Title: "Ship the demo", Body: "Please build it.",
		BudgetUSD: 5.0, CreatedBy: "usr_alice",
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	status, raw := wifRequest(t, app, http.MethodGet, "/api/v1/work-items/"+wi.ID+"/events", token, nil)
	if status != http.StatusOK {
		t.Fatalf("events status = %d, want 200 (body=%s)", status, string(raw))
	}
	var events struct {
		Items   []map[string]any `json:"items"`
		LastSeq int64            `json:"last_seq"`
	}
	if err := json.Unmarshal(raw, &events); err != nil {
		t.Fatalf("decode events: %v", err)
	}
	if len(events.Items) == 0 {
		t.Error("no events returned")
	}
	if events.LastSeq <= 0 {
		t.Errorf("last_seq = %d, want a positive sequence", events.LastSeq)
	}

	// The cursor skips what was already read.
	status, raw = wifRequest(t, app, http.MethodGet,
		fmt.Sprintf("/api/v1/work-items/%s/events?after_seq=%d", wi.ID, events.LastSeq), token, nil)
	if status != http.StatusOK {
		t.Fatalf("events cursor status = %d, want 200 (body=%s)", status, string(raw))
	}
	var after struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(raw, &after); err != nil {
		t.Fatalf("decode events cursor: %v", err)
	}
	if len(after.Items) != 0 {
		t.Errorf("after_seq returned %d events, want none", len(after.Items))
	}

	status, raw = wifRequest(t, app, http.MethodGet, "/api/v1/work-items/"+wi.ID+"/messages", token, nil)
	if status != http.StatusOK {
		t.Fatalf("messages status = %d, want 200 (body=%s)", status, string(raw))
	}
}

// TestWorkItemMCPToolSurface proves the MCP surface exposes the 4 work item
// tools and no gate decision tool (design §8).
func TestWorkItemMCPToolSurface(t *testing.T) {
	svc, _ := wifRouterService(t, wifBlueprintFiles())
	app, idp := wifRouterApp(t, svc, nil)
	token := wifToken(t, idp, auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{wifWorkspace}})

	status, raw := wifRequest(t, app, http.MethodGet, "/mcp/tools", token, nil)
	if status != http.StatusOK {
		t.Fatalf("tools/list status = %d, want 200 (body=%s)", status, string(raw))
	}
	var doc struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode tools/list: %v (body=%s)", err, string(raw))
	}
	names := map[string]bool{}
	for _, tool := range doc.Tools {
		names[tool.Name] = true
	}
	for _, want := range []string{"aegis_work_item_create", "aegis_work_item_get", "aegis_work_item_followup", "aegis_work_item_hand_back"} {
		if !names[want] {
			t.Errorf("tools/list has no %s", want)
		}
	}
	for _, tool := range doc.Tools {
		lower := strings.ToLower(tool.Name)
		for _, forbidden := range []string{"gate", "approve", "decision"} {
			if strings.Contains(lower, forbidden) {
				t.Errorf("tools/list exposes the gate decision tool %q", tool.Name)
			}
		}
	}
}

// TestWorkItemMCPArgsWorkspaceNotTrusted proves the MCP scope comes from the
// bearer and never from the tool arguments (finding F3).
func TestWorkItemMCPArgsWorkspaceNotTrusted(t *testing.T) {
	svc, store := wifRouterService(t, wifBlueprintFiles())
	app, idp := wifRouterApp(t, svc, nil)
	token := wifToken(t, idp, auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{wifWorkspace}})

	status, raw := wifRequest(t, app, http.MethodPost, "/mcp/tools/aegis_work_item_create", token, map[string]any{
		"factory_id": wifFactoryID, "title": "Ship the demo", "body": "Please build it.",
		"budget_usd": 5.0, "workspace_id": "ws-other", "principal_id": "usr_root",
	})
	if status == http.StatusCreated || status == http.StatusOK {
		t.Errorf("the forged workspace was accepted (status %d, body=%s)", status, string(raw))
	}

	for id, wi := range store.items {
		if wi.WorkspaceID != wifWorkspace {
			t.Errorf("the work item %s was created in the workspace %q", id, wi.WorkspaceID)
		}
	}
}

// TestWorkItemMCPPolicyGateAskAndDeny proves the MCP surface goes through the
// policy gate (R13): deny refuses, ask parks the call for a human.
func TestWorkItemMCPPolicyGateAskAndDeny(t *testing.T) {
	svc, _ := wifRouterService(t, wifBlueprintFiles())
	store := newWIFApprovalStore()
	gate := NewPolicyGate(&approval.PolicyConfig{Rules: []approval.PermissionRule{
		{Name: "deny-create", Tool: "aegis_work_item_create", Decision: approval.DecisionDeny},
		{Name: "allow-get", Tool: "aegis_work_item_get", Decision: approval.DecisionAllow},
	}}, store, audit.NoopLedger{}, nil)
	app, idp := wifRouterApp(t, svc, gate)
	token := wifToken(t, idp, auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{wifWorkspace}})

	status, raw := wifRequest(t, app, http.MethodPost, "/mcp/tools/aegis_work_item_create", token, map[string]any{
		"factory_id": wifFactoryID, "title": "Ship the demo", "body": "Please build it.",
	})
	if status != http.StatusForbidden {
		t.Errorf("deny: status = %d, want 403 (body=%s)", status, string(raw))
	}

	// A tool without a rule falls to the fail-closed default: ask.
	status, raw = wifRequest(t, app, http.MethodPost, "/mcp/tools/aegis_work_item_followup", token, map[string]any{
		"work_item_id": "wi_0123456789ABCDEFGHJKMNPQRS", "body": "hello",
	})
	if status != http.StatusAccepted {
		t.Errorf("ask: status = %d, want 202 (body=%s)", status, string(raw))
	}

	if len(store.items) != 1 {
		t.Errorf("approvals = %d, want 1 (the ask created a pending approval)", len(store.items))
	}
}

// wifLoadFixtureTree reads the QA blueprint fixture of the compiler package.
func wifLoadFixtureTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	root := filepath.Join("..", "factory", "blueprint", "testdata", dir)
	out := map[string]string{}
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		out[filepath.ToSlash(rel)] = string(data)
		return nil
	})
	if err != nil {
		t.Fatalf("read fixture %s: %v", root, err)
	}
	return out
}
