// integration test file for F16 (design section 12).
//
// The in-memory fakes are shared with the work item service test.
package integration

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
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/queue"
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

// ---- integration helpers -------------------------------------------------

// wifLoadFixtureTree reads the QA blueprint fixture tree of the compiler package.
func wifLoadFixtureTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	root := filepath.Join("..", "..", "internal", "factory", "blueprint", "testdata", dir)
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

// ---- flow tests ---------------------------------------------------------

// TestWorkItemFlowCreateToDone drives the whole F16 flow: create -> stage ->
// gate -> stage -> done (design §3, §5, §6).
func TestWorkItemFlowCreateToDone(t *testing.T) {
	ctx := context.Background()
	h := wifNewHarness(t, wifBlueprintFiles())

	if err := h.svc.Advance(ctx, h.wi.ID); err != nil {
		t.Fatalf("advance: %v", err)
	}
	runs := h.store.runsFor(h.wi.ID)
	if len(runs) != 1 || runs[0].Stage != "spec" {
		t.Fatalf("stage runs = %+v, want the spec stage", runs)
	}

	// Complete the spec stage, then the implement stage: the gate opens.
	if err := h.svc.OnRunTerminal(ctx, runs[0].RunID, "completed", "", nil, "", ""); err != nil {
		t.Fatalf("run terminal: %v", err)
	}
	runs = h.store.runsFor(h.wi.ID)
	if len(runs) != 2 || runs[1].Stage != "implement" {
		t.Fatalf("stage runs = %+v, want the implement stage", runs)
	}
	if err := h.svc.OnRunTerminal(ctx, runs[1].RunID, "completed", "", nil, "", ""); err != nil {
		t.Fatalf("run terminal 2: %v", err)
	}

	wi, err := h.svc.Get(ctx, h.wi.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if wi.State != workitem.StateAwaitingGate {
		t.Errorf("state = %q, want %q", wi.State, workitem.StateAwaitingGate)
	}

	// Approve the gate: the flow continues to the end of the blueprint.
	approvals := h.approvals.all()
	if len(approvals) != 1 {
		t.Fatalf("approvals = %d, want 1", len(approvals))
	}
	decided := h.approvals.decide(approvals[0].ID, capability.ApprovalApproved, "usr_bob", "looks good")
	if err := h.svc.OnGateApproval(ctx, decided); err != nil {
		t.Fatalf("gate approval: %v", err)
	}

	wi, err = h.svc.Get(ctx, h.wi.ID)
	if err != nil {
		t.Fatalf("get 2: %v", err)
	}
	if wi.State != workitem.StateDone {
		t.Errorf("state = %q, want %q", wi.State, workitem.StateDone)
	}

	events := h.store.eventsFor(h.wi.ID)
	for _, want := range []string{"work_item.created", "stage.started", "stage.completed", "gate.opened", "gate.decided", "work_item.transition", "work_item.completed"} {
		if !wifHasEvent(events, want) {
			t.Errorf("the timeline has no %s event", want)
		}
	}
}

// TestWorkItemFlowSecondGateOpensAfterDecision proves the ordered pause points
// of design §5.4: after the first gate is decided, the next gate of the same
// stage must open (one gate at a time).
func TestWorkItemFlowSecondGateOpensAfterDecision(t *testing.T) {
	ctx := context.Background()
	files := wifLoadFixtureTree(t, "stages")
	if len(files) == 0 {
		t.Fatal("the blueprint fixture tree is empty")
	}
	h := wifNewHarness(t, files)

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
		t.Fatalf("approvals = %d, want 1 (the first gate of the stage)", len(approvals))
	}
	decided := h.approvals.decide(approvals[0].ID, capability.ApprovalApproved, "usr_bob", "looks good")
	if err := h.svc.OnGateApproval(ctx, decided); err != nil {
		t.Fatalf("gate approval: %v", err)
	}

	wi, err := h.svc.Get(ctx, h.wi.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if wi.State != workitem.StateAwaitingGate {
		t.Errorf("design 5.4 violated: after the first gate is decided the next gate of the stage must open (one gate at a time); state = %q, want %q", wi.State, workitem.StateAwaitingGate)
	}
	if got := len(h.approvals.all()); got != 2 {
		t.Errorf("design 5.4 violated: approvals = %d, want 2 (the second gate of the stage must open)", got)
	}
}

// TestWorkItemFlowIdempotentReplayHasNoNewEvent proves a replayed create
// returns the same work item and adds no event (design §9).
func TestWorkItemFlowIdempotentReplayHasNoNewEvent(t *testing.T) {
	ctx := context.Background()
	h := wifNewHarness(t, wifBlueprintFiles())

	before := len(h.store.eventsFor(h.wi.ID))
	replay, isReplay, err := h.svc.Create(ctx, workitem.CreateInput{
		FactoryID: wifFactoryID, Title: "Ship the demo", Body: "Please build it.",
		IdempotencyKey: "key-1", BudgetUSD: 5.0, CreatedBy: "usr_alice",
	})
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if !isReplay {
		t.Error("the second create is not a replay")
	}
	if replay.ID != h.wi.ID {
		t.Errorf("replay id = %q, want %q", replay.ID, h.wi.ID)
	}
	if after := len(h.store.eventsFor(h.wi.ID)); after != before {
		t.Errorf("event count = %d, want %d (a replay adds no event)", after, before)
	}
}
