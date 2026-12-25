// service_test.go — F16 service unit tests (design §3, §5, §6, §7, §11, §12).
//
// The fakes implement the whole workitem.Store contract in memory, plus the
// enqueuer, the approval broker and the task budget, so the service can be
// driven end to end without a database.
package workitem

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/queue"
)

// ---- in-memory fakes ----------------------------------------------------

// wifStore is an in-memory Store.
type wifStore struct {
	claims    *BranchClaimRegistry
	mu        sync.Mutex
	factories map[string]definition.Factory
	snapshots map[string]definition.Snapshot
	items     map[string]WorkItem
	idem      map[string]string
	runs      map[string]StageRun
	runOrder  []string
	events    map[string][]Event
	messages  map[string][]Message
	gates     map[string]GateDecision
	gateOrder []string
	evidence  map[string]Evidence
	seq       int64
	msgID     int64
}

func newWIFStore() *wifStore {
	return &wifStore{
		factories: map[string]definition.Factory{},
		snapshots: map[string]definition.Snapshot{},
		items:     map[string]WorkItem{},
		idem:      map[string]string{},
		runs:      map[string]StageRun{},
		events:    map[string][]Event{},
		messages:  map[string][]Message{},
		gates:     map[string]GateDecision{},
		evidence:  map[string]Evidence{},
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
		return definition.Snapshot{}, ErrNotFound
	}
	return snap, nil
}

func (s *wifStore) ActiveDefinition(_ context.Context, factoryID string) (definition.Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.factories[factoryID]
	if !ok {
		return definition.Snapshot{}, ErrNotFound
	}
	snap, ok := s.snapshots[f.DefinitionID]
	if !ok {
		return definition.Snapshot{}, ErrNotFound
	}
	return snap, nil
}

func (s *wifStore) CreateIdempotent(_ context.Context, wi WorkItem) (WorkItem, bool, error) {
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

func (s *wifStore) Get(_ context.Context, id string) (WorkItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	wi, ok := s.items[id]
	if !ok {
		return WorkItem{}, ErrNotFound
	}
	return wi, nil
}

func (s *wifStore) List(_ context.Context, factoryID, state, source, _ string, limit int) ([]WorkItem, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []WorkItem{}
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

func (s *wifStore) Lock(_ context.Context, id string) (WorkItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	wi, ok := s.items[id]
	if !ok {
		return WorkItem{}, ErrNotFound
	}
	return wi, nil
}

func (s *wifStore) Save(_ context.Context, wi WorkItem) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	wi.StateVersion++
	s.items[wi.ID] = wi
	return nil
}

func (s *wifStore) CreateStageRun(_ context.Context, sr StageRun) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runs[sr.ID] = sr
	s.runOrder = append(s.runOrder, sr.ID)
	return nil
}

func (s *wifStore) GetStageRun(_ context.Context, id string) (StageRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sr, ok := s.runs[id]
	if !ok {
		return StageRun{}, ErrNotFound
	}
	return sr, nil
}

func (s *wifStore) ActiveStageRun(_ context.Context, wiID string) (*StageRun, error) {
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

func (s *wifStore) ClaimStageRunTerminal(_ context.Context, id, state, outputText string, outputJSON map[string]any, errCode, errMsg string) (*StageRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sr, ok := s.runs[id]
	if !ok {
		return nil, ErrNotFound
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

func (s *wifStore) ListStageRuns(_ context.Context, wiID string) ([]StageRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []StageRun
	for _, id := range s.runOrder {
		if r := s.runs[id]; r.WorkItemID == wiID {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *wifStore) ClaimBranch(_ context.Context, repo, branch, wiID string) error {
	if s.claims == nil {
		s.claims = NewBranchClaimRegistry()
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

func (s *wifStore) AppendEvent(ctx context.Context, ev Event) (Event, error) {
	wiID := WorkItemIDFromContext(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	ev.Seq = s.seq
	s.events[wiID] = append(s.events[wiID], ev)
	return ev, nil
}

func (s *wifStore) ListEvents(_ context.Context, wiID string, afterSeq int64, limit int, typ string) ([]Event, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Event{}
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

func (s *wifStore) AppendMessage(_ context.Context, m Message) (Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.msgID++
	m.ID = s.msgID
	s.messages[m.WorkItemID] = append(s.messages[m.WorkItemID], m)
	return m, nil
}

func (s *wifStore) ListMessages(_ context.Context, wiID string, afterID int64, limit int) ([]Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Message{}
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

func (s *wifStore) CreateGateDecision(_ context.Context, gd GateDecision) (GateDecision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gates[gd.ID] = gd
	s.gateOrder = append(s.gateOrder, gd.ID)
	return gd, nil
}

func (s *wifStore) GetGateDecision(_ context.Context, id string) (GateDecision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	gd, ok := s.gates[id]
	if !ok {
		return GateDecision{}, ErrNotFound
	}
	return gd, nil
}

func (s *wifStore) LatestGateDecision(_ context.Context, stageRunID, gate string) (*GateDecision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var latest *GateDecision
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

func (s *wifStore) ClaimGateDecision(_ context.Context, id, decision, decidedBy, reason string) (*GateDecision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	gd, ok := s.gates[id]
	if !ok {
		return nil, ErrNotFound
	}
	if gd.Decision != DecisionPending {
		return nil, nil
	}
	gd.Decision = decision
	gd.DecidedBy = decidedBy
	gd.Reason = reason
	s.gates[id] = gd
	out := gd
	return &out, nil
}

func (s *wifStore) OpenGates(_ context.Context, wiID string) ([]GateDecision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []GateDecision{}
	for _, id := range s.gateOrder {
		gd := s.gates[id]
		if gd.WorkItemID != wiID || gd.Decision != DecisionPending {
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
		if gd.WorkItemID != wiID || gd.Decision != DecisionPending {
			continue
		}
		gd.Decision = DecisionCancelled
		s.gates[id] = gd
		ids = append(ids, gd.ID)
	}
	return ids, nil
}

func (s *wifStore) CreateEvidence(_ context.Context, e Evidence) (Evidence, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.evidence[e.ID] = e
	return e, nil
}

func (s *wifStore) GetEvidence(_ context.Context, id string) (Evidence, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.evidence[id]
	if !ok {
		return Evidence{}, ErrNotFound
	}
	return e, nil
}

func (s *wifStore) TickCandidates(_ context.Context, limit int) ([]WorkItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []WorkItem{}
	for _, wi := range s.items {
		switch wi.State {
		case StateQueued, StateRunning, StateAwaitingGate, StateBlocked:
			out = append(out, wi)
		}
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

// runsFor returns every stage run of one work item, in creation order.
func (s *wifStore) runsFor(wiID string) []StageRun {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []StageRun{}
	for _, id := range s.runOrder {
		sr := s.runs[id]
		if sr.WorkItemID == wiID {
			out = append(out, sr)
		}
	}
	return out
}

// eventsFor returns the timeline events of one work item.
func (s *wifStore) eventsFor(wiID string) []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Event{}, s.events[wiID]...)
}

// evidenceList returns every stored evidence record.
func (s *wifStore) evidenceList() []Evidence {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Evidence{}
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
		return definition.Factory{}, ErrNotFound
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
		return capability.Approval{}, ErrNotFound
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
	svc       *Service
	store     *wifStore
	enqueuer  *wifEnqueuer
	approvals *wifApprovals
	budget    *wifBudget
	ledger    *wifLedger
	wi        WorkItem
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
	svc := NewService(Config{
		Store:     store,
		Factory:   &wifFactoryReader{store: store},
		Enqueuer:  enqueuer,
		Budget:    budget,
		Approvals: approvals,
		Ledger:    ledger,
		Now:       func() time.Time { return time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC) },
	})
	wi, _, err := svc.Create(context.Background(), CreateInput{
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
func wifHasEvent(events []Event, typ string) bool {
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

// ---- service tests ------------------------------------------------------

// TestServiceCreateAndIdempotentReplay proves the create path pins the
// snapshot, sets the budget once and replays an idempotent key without a new
// event (design §7.2, §9).
func TestServiceCreateAndIdempotentReplay(t *testing.T) {
	ctx := context.Background()
	h := wifNewHarness(t, wifBlueprintFiles())

	if h.wi.State != StateQueued {
		t.Errorf("state = %q, want queued", h.wi.State)
	}
	if h.wi.DefinitionSnapshotID != wifSnapshotID {
		t.Errorf("snapshot = %q, want %q", h.wi.DefinitionSnapshotID, wifSnapshotID)
	}
	if h.wi.BudgetLimitTenths <= 0 {
		t.Errorf("budget limit = %d, want a positive limit", h.wi.BudgetLimitTenths)
	}
	events := h.store.eventsFor(h.wi.ID)
	if !wifHasEvent(events, "work_item.created") {
		t.Errorf("no work_item.created event: %v", events)
	}

	// Same idempotency key -> same work item, no new event.
	replay, isReplay, err := h.svc.Create(ctx, CreateInput{
		FactoryID: wifFactoryID, Title: "Ship the demo", Body: "Please build it.",
		IdempotencyKey: "key-1", CreatedBy: "usr_alice",
	})
	if err != nil {
		t.Fatalf("replay create: %v", err)
	}
	if !isReplay {
		t.Error("second create with the same key is not a replay")
	}
	if replay.ID != h.wi.ID {
		t.Errorf("replay id = %q, want %q", replay.ID, h.wi.ID)
	}
	if got := len(h.store.eventsFor(h.wi.ID)); got != len(events) {
		t.Errorf("event count = %d, want %d (a replay adds no event)", got, len(events))
	}
}

// TestServiceCreateFromQAFixture compiles the QA blueprint fixture of the
// compiler package (3 stages, 2 gates, one nested scope).
func TestServiceCreateFromQAFixture(t *testing.T) {
	files := wifLoadFixtureTree(t, "stages")
	if len(files) == 0 {
		t.Fatal("the blueprint fixture tree is empty")
	}
	h := wifNewHarness(t, files)
	if h.wi.State != StateQueued {
		t.Errorf("state = %q, want queued", h.wi.State)
	}
}

// TestServiceEntryUsesDeterministicFastPath proves a single unconditional
// start edge is taken without a foreman turn (design §5.2, §5.5).
func TestServiceEntryUsesDeterministicFastPath(t *testing.T) {
	ctx := context.Background()
	h := wifNewHarness(t, wifBlueprintFiles())

	if err := h.svc.Advance(ctx, h.wi.ID); err != nil {
		t.Fatalf("advance: %v", err)
	}
	runs := h.store.runsFor(h.wi.ID)
	if len(runs) != 1 {
		t.Fatalf("stage runs = %d, want exactly 1", len(runs))
	}
	if runs[0].Kind != KindStage {
		t.Errorf("run kind = %q, want %q (no foreman turn on the fast path)", runs[0].Kind, KindStage)
	}
	if runs[0].Stage != "spec" {
		t.Errorf("run stage = %q, want spec", runs[0].Stage)
	}
	if runs[0].RunID == "" {
		t.Error("the stage run has no run_id (F16-L1)")
	}

	tasks := h.enqueuer.recorded()
	if len(tasks) != 1 {
		t.Fatalf("enqueued tasks = %d, want 1", len(tasks))
	}
	if tasks[0].RunID != runs[0].RunID {
		t.Errorf("enqueued run id = %q, want %q", tasks[0].RunID, runs[0].RunID)
	}

	// The entry decision is recorded as deterministic evidence.
	found := false
	for _, ev := range h.store.evidenceList() {
		if ev.Kind == EvidenceEntry && ev.Method == MethodDeterministic {
			found = true
		}
	}
	if !found {
		t.Error("no deterministic entry evidence was recorded")
	}
}

// TestServiceStageCompletedOpensGate drives the stage to the gate and checks
// the approval payload of design §6.
func TestServiceStageCompletedOpensGate(t *testing.T) {
	ctx := context.Background()
	h := wifNewHarness(t, wifBlueprintFiles())

	if err := h.svc.Advance(ctx, h.wi.ID); err != nil {
		t.Fatalf("advance: %v", err)
	}
	// Complete the spec stage -> implement is dispatched.
	if err := h.svc.OnRunTerminal(ctx, h.store.runsFor(h.wi.ID)[0].RunID, "completed", "", nil, "", ""); err != nil {
		t.Fatalf("run terminal: %v", err)
	}
	// Complete the implement stage -> the gate opens.
	runs := h.store.runsFor(h.wi.ID)
	if len(runs) != 2 {
		t.Fatalf("stage runs = %d, want 2", len(runs))
	}
	if err := h.svc.OnRunTerminal(ctx, runs[1].RunID, "completed", "", nil, "", ""); err != nil {
		t.Fatalf("run terminal 2: %v", err)
	}

	wi, err := h.svc.Get(ctx, h.wi.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if wi.State != StateAwaitingGate {
		t.Errorf("state = %q, want %q", wi.State, StateAwaitingGate)
	}

	approvals := h.approvals.all()
	if len(approvals) != 1 {
		t.Fatalf("approvals = %d, want 1", len(approvals))
	}
	a := approvals[0]
	if a.Action != "factory.gate" {
		t.Errorf("approval action = %q, want factory.gate", a.Action)
	}
	if a.TaskID != "wi:"+h.wi.ID {
		t.Errorf("approval task id = %q, want wi:%s", a.TaskID, h.wi.ID)
	}
	if a.RunID != "" {
		t.Errorf("approval run id = %q, want empty (design §6)", a.RunID)
	}
	if a.PrincipalID != "system:foreman" {
		t.Errorf("approval principal = %q, want system:foreman", a.PrincipalID)
	}
	for _, key := range []string{"work_item_id", "stage", "gate", "stage_run_id", "attempt", "prompt", "outputs"} {
		if _, ok := a.Payload[key]; !ok {
			t.Errorf("approval payload misses %q", key)
		}
	}

	if !wifHasEvent(h.store.eventsFor(h.wi.ID), "gate.opened") {
		t.Error("no gate.opened event")
	}
	gates, _ := h.store.OpenGates(ctx, h.wi.ID)
	if len(gates) != 1 || gates[0].Decision != DecisionPending {
		t.Errorf("open gates = %+v, want one pending gate", gates)
	}
}

// TestServiceGateApproveAndDeny maps the approval state to the gate decision.
func TestServiceGateApproveAndDeny(t *testing.T) {
	ctx := context.Background()

	for _, tc := range []struct {
		name     string
		state    capability.ApprovalState
		decision string
	}{
		{"approve", capability.ApprovalApproved, DecisionApproved},
		{"deny", capability.ApprovalDenied, DecisionChangesRequested},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := wifNewHarness(t, wifBlueprintFiles())
			if err := h.svc.Advance(ctx, h.wi.ID); err != nil {
				t.Fatalf("advance: %v", err)
			}
			if err := h.svc.OnRunTerminal(ctx, h.store.runsFor(h.wi.ID)[0].RunID, "completed", "", nil, "", ""); err != nil {
				t.Fatalf("run terminal: %v", err)
			}
			runs := h.store.runsFor(h.wi.ID)
			if err := h.svc.OnRunTerminal(ctx, runs[1].RunID, "completed", "", nil, "", ""); err != nil {
				t.Fatalf("run terminal 2: %v", err)
			}
			approvals := h.approvals.all()
			if len(approvals) != 1 {
				t.Fatalf("approvals = %d, want 1", len(approvals))
			}
			decided := h.approvals.decide(approvals[0].ID, tc.state, "usr_bob", "reviewed")
			if err := h.svc.OnGateApproval(ctx, decided); err != nil {
				t.Fatalf("gate approval hook: %v", err)
			}
			gd, err := h.store.GetGateDecision(ctx, wifGateID(h, h.wi.ID))
			if err != nil {
				t.Fatalf("gate decision: %v", err)
			}
			if gd.Decision != tc.decision {
				t.Errorf("gate decision = %q, want %q", gd.Decision, tc.decision)
			}
			if !wifHasEvent(h.store.eventsFor(h.wi.ID), "gate.decided") {
				t.Error("no gate.decided event")
			}
		})
	}
}

// wifGateID returns the id of the first gate decision of a work item.
func wifGateID(h *wifHarness, wiID string) string {
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	for _, id := range h.store.gateOrder {
		gd := h.store.gates[id]
		if gd.WorkItemID == wiID {
			return gd.ID
		}
	}
	return ""
}

// TestServiceGateExpiredReissuesApproval proves an expired gate reissues a
// new approval and keeps the item awaiting the human (design §6).
func TestServiceGateExpiredReissuesApproval(t *testing.T) {
	ctx := context.Background()
	h := wifNewHarness(t, wifBlueprintFiles())

	if err := h.svc.Advance(ctx, h.wi.ID); err != nil {
		t.Fatalf("advance: %v", err)
	}
	if err := h.svc.OnRunTerminal(ctx, h.store.runsFor(h.wi.ID)[0].RunID, "completed", "", nil, "", ""); err != nil {
		t.Fatalf("run terminal: %v", err)
	}
	runs := h.store.runsFor(h.wi.ID)
	if err := h.svc.OnRunTerminal(ctx, runs[1].RunID, "completed", "", nil, "", ""); err != nil {
		t.Fatalf("run terminal 2: %v", err)
	}

	approvals := h.approvals.all()
	if len(approvals) != 1 {
		t.Fatalf("approvals = %d, want 1", len(approvals))
	}
	expired := h.approvals.decide(approvals[0].ID, capability.ApprovalExpired, "system:escalation", "expired")
	if err := h.svc.OnGateApproval(ctx, expired); err != nil {
		t.Fatalf("gate approval hook: %v", err)
	}

	wi, err := h.svc.Get(ctx, h.wi.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if wi.State != StateAwaitingGate {
		t.Errorf("state = %q, want %q (an expired gate waits for a human again)", wi.State, StateAwaitingGate)
	}
	all := h.approvals.all()
	if len(all) != 2 {
		t.Errorf("approvals = %d, want 2 (the expired one plus the reissue)", len(all))
	}
	if all[1].ID == all[0].ID {
		t.Error("the reissue reused the expired approval id")
	}

	open, _ := h.store.OpenGates(ctx, h.wi.ID)
	if len(open) != 1 {
		t.Errorf("open gates = %d, want 1", len(open))
	}
}

// TestServiceForemanInvalidEnvelopeFailsAfterOneRetry proves an invalid
// foreman decision is retried once and then fails the work item
// (design §5.5, §11).
func TestServiceForemanInvalidEnvelopeFailsAfterOneRetry(t *testing.T) {
	ctx := context.Background()
	h := wifNewHarness(t, wifConditionalFiles())

	if err := h.svc.Advance(ctx, h.wi.ID); err != nil {
		t.Fatalf("advance: %v", err)
	}
	// The spec stage completes -> the conditional edge needs a foreman turn.
	if err := h.svc.OnRunTerminal(ctx, h.store.runsFor(h.wi.ID)[0].RunID, "completed", "", nil, "", ""); err != nil {
		t.Fatalf("run terminal: %v", err)
	}
	foreman := wifLastForemanRun(h.store.runsFor(h.wi.ID))
	if foreman == nil {
		t.Fatal("no foreman turn was dispatched for the conditional edge")
	}

	// An invalid decision: the rule index does not exist.
	bad := wifDecision(`{"action":"advance","to":"implement","rule_index":7}`)
	if err := h.svc.OnRunTerminal(ctx, foreman.RunID, "completed", bad, nil, "", ""); err != nil {
		t.Fatalf("run terminal: %v", err)
	}
	// The first invalid answer is retried once.
	retry := wifLastForemanRun(h.store.runsFor(h.wi.ID))
	if retry == nil || retry.RunID == foreman.RunID {
		t.Fatal("the invalid foreman decision was not retried")
	}
	if retry.Attempt != 2 {
		t.Errorf("retry attempt = %d, want 2", retry.Attempt)
	}

	// The second invalid answer fails the work item.
	if err := h.svc.OnRunTerminal(ctx, retry.RunID, "completed", bad, nil, "", ""); err != nil {
		t.Fatalf("run terminal 2: %v", err)
	}
	wi, err := h.svc.Get(ctx, h.wi.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if wi.State != StateFailed {
		t.Errorf("state = %q, want %q", wi.State, StateFailed)
	}
	found := false
	for _, ev := range h.store.eventsFor(h.wi.ID) {
		if ev.Type == "work_item.transition" && ev.Payload["reason"] == "foreman_decision_invalid" {
			found = true
		}
	}
	if !found {
		t.Error("no transition with reason foreman_decision_invalid")
	}
}

// TestServiceForemanAskHumanThenFollowup proves a foreman question parks the
// item in awaiting_human and the answer resumes it (design §5.5, §7.3).
func TestServiceForemanAskHumanThenFollowup(t *testing.T) {
	ctx := context.Background()
	h := wifNewHarness(t, wifConditionalFiles())

	if err := h.svc.Advance(ctx, h.wi.ID); err != nil {
		t.Fatalf("advance: %v", err)
	}
	if err := h.svc.OnRunTerminal(ctx, h.store.runsFor(h.wi.ID)[0].RunID, "completed", "", nil, "", ""); err != nil {
		t.Fatalf("run terminal: %v", err)
	}
	foreman := wifLastForemanRun(h.store.runsFor(h.wi.ID))
	if foreman == nil {
		t.Fatal("no foreman turn was dispatched")
	}

	question := wifDecision(`{"action":"ask_human","question":"Which branch should I use?"}`)
	if err := h.svc.OnRunTerminal(ctx, foreman.RunID, "completed", question, nil, "", ""); err != nil {
		t.Fatalf("run terminal: %v", err)
	}
	wi, err := h.svc.Get(ctx, h.wi.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if wi.State != StateAwaitingHuman {
		t.Errorf("state = %q, want %q", wi.State, StateAwaitingHuman)
	}
	msgs, _ := h.store.ListMessages(ctx, h.wi.ID, 0, 10)
	if len(msgs) == 0 || msgs[0].MessageKind != "question" {
		t.Errorf("messages = %+v, want a question", msgs)
	}

	// The human answers: the item runs again.
	if _, _, err := h.svc.Followup(ctx, h.wi.ID, "Use the main branch.", "", 0, "human", "usr_alice"); err != nil {
		t.Fatalf("followup: %v", err)
	}
	wi, err = h.svc.Get(ctx, h.wi.ID)
	if err != nil {
		t.Fatalf("get 2: %v", err)
	}
	if wi.State != StateRunning {
		t.Errorf("state = %q, want %q after the followup", wi.State, StateRunning)
	}
}

// TestServiceBudgetExhaustedBlocksDispatch proves the budget guard stops the
// dispatch instead of enqueueing (design §5.3a).
func TestServiceBudgetExhaustedBlocksDispatch(t *testing.T) {
	ctx := context.Background()
	h := wifNewHarness(t, wifBlueprintFiles())

	h.budget.charge(h.wi.BudgetTaskID, int(h.wi.BudgetLimitTenths))
	if err := h.svc.Advance(ctx, h.wi.ID); err != nil {
		t.Fatalf("advance: %v", err)
	}
	wi, err := h.svc.Get(ctx, h.wi.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if wi.State != StateBlocked {
		t.Errorf("state = %q, want %q", wi.State, StateBlocked)
	}
	if tasks := h.enqueuer.recorded(); len(tasks) != 0 {
		t.Errorf("enqueued %d task(s) although the budget was exhausted", len(tasks))
	}
	found := false
	for _, ev := range h.store.eventsFor(h.wi.ID) {
		if ev.Type == "work_item.transition" && ev.Payload["reason"] == "budget_exhausted" {
			found = true
		}
	}
	if !found {
		t.Error("no transition with reason budget_exhausted")
	}
}

// TestServiceCancelCancelsRunAndGates proves cancel stops the active run and
// the pending gates (design §7.3).
func TestServiceCancelCancelsRunAndGates(t *testing.T) {
	ctx := context.Background()
	h := wifNewHarness(t, wifBlueprintFiles())

	if err := h.svc.Advance(ctx, h.wi.ID); err != nil {
		t.Fatalf("advance: %v", err)
	}
	run := h.store.runsFor(h.wi.ID)[0]

	wi, runs, gates, err := h.svc.Cancel(ctx, h.wi.ID, "no longer needed", "usr_alice")
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if wi.State != StateCancelled {
		t.Errorf("state = %q, want %q", wi.State, StateCancelled)
	}
	if len(runs) != 1 || runs[0] != run.RunID {
		t.Errorf("cancelled runs = %v, want [%s]", runs, run.RunID)
	}
	if len(gates) != 0 {
		t.Errorf("cancelled gates = %v, want none", gates)
	}
	claimed, _ := h.store.GetStageRun(ctx, run.ID)
	if claimed.State != "cancelled" {
		t.Errorf("stage run state = %q, want cancelled", claimed.State)
	}
}

// TestServiceMergeNotificationCompletesWorkItem proves the merge seam stores
// the merge commit and finishes the item (design §7.5).
func TestServiceMergeNotificationCompletesWorkItem(t *testing.T) {
	ctx := context.Background()
	h := wifNewHarness(t, wifBlueprintFiles())

	wi := h.wi
	wi.State = StateRunning
	if err := h.store.Save(ctx, wi); err != nil {
		t.Fatalf("save: %v", err)
	}

	if err := h.svc.OnMergeNotification(ctx, MergeNotification{
		WorkItemID: h.wi.ID, PRURL: "https://example.test/pr/7", MergeCommitSHA: strings.Repeat("a", 40),
	}); err != nil {
		t.Fatalf("merge notification: %v", err)
	}
	got, err := h.svc.Get(ctx, h.wi.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.State != StateDone {
		t.Errorf("state = %q, want %q (the merge notification finishes the item)", got.State, StateDone)
	}
	if got.Result["merge_commit_sha"] == nil {
		t.Error("the merge commit was not stored in the result")
	}
}

// TestServiceEveryStageRunHasRunIDAndOneDispatchPath proves F16-L1: every
// stage run carries a run id and every dispatch goes through the enqueuer.
func TestServiceEveryStageRunHasRunIDAndOneDispatchPath(t *testing.T) {
	ctx := context.Background()
	h := wifNewHarness(t, wifBlueprintFiles())

	if err := h.svc.Advance(ctx, h.wi.ID); err != nil {
		t.Fatalf("advance: %v", err)
	}
	if err := h.svc.OnRunTerminal(ctx, h.store.runsFor(h.wi.ID)[0].RunID, "completed", "", nil, "", ""); err != nil {
		t.Fatalf("run terminal: %v", err)
	}
	runs := h.store.runsFor(h.wi.ID)
	if len(runs) != 2 {
		t.Fatalf("stage runs = %d, want 2", len(runs))
	}
	if err := h.svc.OnRunTerminal(ctx, runs[1].RunID, "completed", "", nil, "", ""); err != nil {
		t.Fatalf("run terminal 2: %v", err)
	}

	for _, sr := range h.store.runsFor(h.wi.ID) {
		if sr.RunID == "" {
			t.Errorf("stage run %s has no run_id (F16-L1)", sr.ID)
		}
		if !strings.HasPrefix(sr.RunID, "run_") {
			t.Errorf("stage run %s has the run id %q, want a run_ id", sr.ID, sr.RunID)
		}
	}

	tasks := h.enqueuer.recorded()
	if len(tasks) != len(h.store.runsFor(h.wi.ID)) {
		t.Errorf("enqueued %d task(s) for %d stage run(s) (F16-L1: one dispatch path)", len(tasks), len(h.store.runsFor(h.wi.ID)))
	}
	for _, task := range tasks {
		if task.RunID == "" {
			t.Error("an enqueued task has no run id (F16-L1)")
		}
		if task.TaskID != h.wi.BudgetTaskID {
			t.Errorf("task id = %q, want the shared budget task %q", task.TaskID, h.wi.BudgetTaskID)
		}
	}
}

// TestServiceTransitionsHaveEvidenceAndAudit proves F16-L2: every decision
// carries an evidence row and the audit trail.
func TestServiceTransitionsHaveEvidenceAndAudit(t *testing.T) {
	ctx := context.Background()
	h := wifNewHarness(t, wifBlueprintFiles())

	if err := h.svc.Advance(ctx, h.wi.ID); err != nil {
		t.Fatalf("advance: %v", err)
	}
	if err := h.svc.OnRunTerminal(ctx, h.store.runsFor(h.wi.ID)[0].RunID, "completed", "", nil, "", ""); err != nil {
		t.Fatalf("run terminal: %v", err)
	}
	runs := h.store.runsFor(h.wi.ID)
	if err := h.svc.OnRunTerminal(ctx, runs[1].RunID, "completed", "", nil, "", ""); err != nil {
		t.Fatalf("run terminal 2: %v", err)
	}

	evidence := map[string]bool{}
	for _, ev := range h.store.evidenceList() {
		evidence[ev.ID] = true
	}
	decisions := 0
	for _, ev := range h.store.eventsFor(h.wi.ID) {
		if ev.Type != "work_item.transition" {
			continue
		}
		id, _ := ev.Payload["decision_id"].(string)
		if id == "" {
			continue
		}
		decisions++
		if !evidence[id] {
			t.Errorf("the transition carries the decision %q but no evidence row exists (F16-L2)", id)
		}
	}
	if decisions == 0 {
		t.Error("no transition carried a decision id")
	}

	actions := h.ledger.actions()
	if !wifContains(actions, "work_item.transition") {
		t.Errorf("no work_item.transition in the audit trail: %v", actions)
	}
	if !wifContains(actions, "stage.completed") {
		t.Errorf("no stage.completed in the audit trail: %v", actions)
	}
	if !wifContains(actions, "work_item.created") {
		t.Errorf("no work_item.created in the audit trail: %v", actions)
	}
}

// wifLastForemanRun returns the newest foreman turn of a work item.
func wifLastForemanRun(runs []StageRun) *StageRun {
	for i := len(runs) - 1; i >= 0; i-- {
		if runs[i].Kind == KindForemanTurn {
			out := runs[i]
			return &out
		}
	}
	return nil
}

// wifLoadFixtureTree reads the QA blueprint fixture of the compiler package.
func wifLoadFixtureTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	root := filepath.Join("..", "blueprint", "testdata", dir)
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
