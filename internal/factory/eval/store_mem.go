package eval

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"
)

// MemoryStore is a thread-safe in-memory Store used in dev and integration tests.
// It enforces the same invariants as 0019_scorers_benchmarks.sql.
type MemoryStore struct {
	mu sync.Mutex

	scorers     map[string]ScorerResult
	scorerOrder []string
	dedupe      map[string]string // dedupe_key -> id
	suites      map[string]BenchmarkSuiteRecord
	tasks       map[string]BenchmarkTaskRecord
	runs        map[string]BenchmarkRun
	runOrder    []string
	idem        map[string]string // (ws,fac,key) -> run_id
	trials      map[string]BenchmarkTrial
	trialOrder  []string
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		scorers: map[string]ScorerResult{}, dedupe: map[string]string{},
		suites: map[string]BenchmarkSuiteRecord{}, tasks: map[string]BenchmarkTaskRecord{},
		runs: map[string]BenchmarkRun{}, idem: map[string]string{}, trials: map[string]BenchmarkTrial{},
	}
}

var _ Store = (*MemoryStore)(nil)

func (s *MemoryStore) InsertScorerResult(_ context.Context, r ScorerResult) (ScorerResult, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.DedupeKey != "" {
		if id, ok := s.dedupe[r.DedupeKey]; ok {
			return s.scorers[id], false, nil
		}
	}
	if r.ID == "" {
		return ScorerResult{}, false, ErrInvalidRequest
	}
	copyRow := r
	if copyRow.CreatedAt.IsZero() {
		copyRow.CreatedAt = time.Now().UTC()
	}
	if copyRow.DedupeKey != "" {
		s.dedupe[copyRow.DedupeKey] = copyRow.ID
	}
	s.scorers[copyRow.ID] = copyRow
	s.scorerOrder = append(s.scorerOrder, copyRow.ID)
	return copyRow, true, nil
}

func (s *MemoryStore) GetScorerResult(_ context.Context, id string) (ScorerResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.scorers[id]
	if !ok {
		return ScorerResult{}, ErrNotFound
	}
	return r, nil
}

func (s *MemoryStore) ListScorerResults(_ context.Context, f ScorerResultFilter) ([]ScorerResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current := true
	if f.Current != nil {
		current = *f.Current
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	out := make([]ScorerResult, 0, limit)
	for i := len(s.scorerOrder) - 1; i >= 0; i-- {
		r := s.scorers[s.scorerOrder[i]]
		if current && !r.IsCurrent {
			continue
		}
		if f.FactoryID != "" && r.FactoryID != f.FactoryID {
			continue
		}
		if f.RunID != "" && r.RunID != f.RunID {
			continue
		}
		if f.WorkItemID != "" && r.WorkItemID != f.WorkItemID {
			continue
		}
		if f.WorkerSlug != "" && r.WorkerSlug != f.WorkerSlug {
			continue
		}
		if f.Stage != "" && r.Stage != f.Stage {
			continue
		}
		if f.TrialID != "" && r.TrialID != f.TrialID {
			continue
		}
		if f.Status != "" && r.Status != f.Status {
			continue
		}
		if f.Trigger != "" && r.Trigger != f.Trigger {
			continue
		}
		if f.Passed != nil {
			if r.Passed == nil || *r.Passed != *f.Passed {
				continue
			}
		}
		if f.Since != nil && r.CreatedAt.Before(*f.Since) {
			continue
		}
		if f.Until != nil && r.CreatedAt.After(*f.Until) {
			continue
		}
		if f.Cursor != "" && r.ID >= f.Cursor {
			continue
		}
		out = append(out, r)
		if len(out) >= limit {
			break
		}
	}
	// Newest first, matching created_at DESC.
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (s *MemoryStore) ClaimScorerResult(_ context.Context, id string, maxAttempt int, lease time.Duration, now time.Time) (*ScorerResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.scorers[id]
	if !ok {
		return nil, ErrNotFound
	}
	claimable := r.Status == ScorerQueued || (r.Status == ScorerRunning && r.LeaseExpiresAt != nil && r.LeaseExpiresAt.Before(now))
	if !claimable || r.Attempt >= maxAttempt {
		return nil, nil
	}
	r.Status = ScorerRunning
	r.Attempt++
	exp := now.Add(lease)
	r.LeaseExpiresAt = &exp
	s.scorers[id] = r
	cp := r
	return &cp, nil
}

func (s *MemoryStore) SaveScorerResult(_ context.Context, r ScorerResult) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.scorers[r.ID]; !ok {
		return ErrNotFound
	}
	s.scorers[r.ID] = r
	return nil
}

func (s *MemoryStore) SupersedeCurrent(_ context.Context, r ScorerResult) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range s.scorerOrder {
		old := s.scorers[id]
		if old.ID == r.ID {
			continue
		}
		if old.FactoryID == r.FactoryID && old.ScorerSlug == r.ScorerSlug &&
			old.SubjectKind == r.SubjectKind && old.SubjectID == r.SubjectID && old.IsCurrent {
			old.IsCurrent = false
			old.SupersedesID = r.ID
			s.scorers[id] = old
		}
	}
	s.scorers[r.ID] = r
	return nil
}

func (s *MemoryStore) StaleScorerResults(_ context.Context, before time.Time, limit int) ([]ScorerResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []ScorerResult{}
	for _, id := range s.scorerOrder {
		r := s.scorers[id]
		if (r.Status == ScorerQueued || r.Status == ScorerRunning) &&
			(r.LeaseExpiresAt == nil || r.LeaseExpiresAt.Before(before)) {
			out = append(out, r)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (s *MemoryStore) Stats24h(_ context.Context, factoryID, scorerSlug string, now time.Time) (ScorerStats, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var st ScorerStats
	for _, id := range s.scorerOrder {
		r := s.scorers[id]
		if r.FactoryID != factoryID || r.ScorerSlug != scorerSlug || !r.IsCurrent {
			continue
		}
		if now.Sub(r.CreatedAt) > 24*time.Hour {
			continue
		}
		st.Scored++
		switch r.Status {
		case ScorerSucceeded:
			st.Succeeded++
			if r.Passed != nil && *r.Passed {
				st.Passed++
			}
		case ScorerUnknown:
			st.Unknown++
		}
	}
	if st.Succeeded > 0 {
		st.PassRate = float64(st.Passed) / float64(st.Succeeded)
	}
	return st, nil
}

func (s *MemoryStore) UpsertBenchmarkSuite(_ context.Context, suite BenchmarkSuiteRecord, tasks []BenchmarkTaskRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, existing := range s.suites {
		if existing.DefinitionSnapshotID == suite.DefinitionSnapshotID && existing.SuiteSlug == suite.SuiteSlug && k != suite.ID {
			delete(s.suites, k)
			for tid, t := range s.tasks {
				if t.SuiteID == k {
					delete(s.tasks, tid)
				}
			}
		}
	}
	s.suites[suite.ID] = suite
	for _, t := range tasks {
		s.tasks[t.ID] = t
	}
	return nil
}

func (s *MemoryStore) GetBenchmarkSuite(_ context.Context, definitionSnapshotID, suiteSlug string) (BenchmarkSuiteRecord, []BenchmarkTaskRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, suite := range s.suites {
		if suite.DefinitionSnapshotID == definitionSnapshotID && suite.SuiteSlug == suiteSlug {
			out := []BenchmarkTaskRecord{}
			for _, t := range s.tasks {
				if t.SuiteID == suite.ID {
					out = append(out, t)
				}
			}
			sort.Slice(out, func(i, j int) bool { return out[i].Position < out[j].Position })
			return suite, out, nil
		}
	}
	return BenchmarkSuiteRecord{}, nil, ErrNotFound
}

func (s *MemoryStore) ListBenchmarkSuites(_ context.Context, definitionSnapshotID string) ([]BenchmarkSuiteRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []BenchmarkSuiteRecord{}
	for _, suite := range s.suites {
		if definitionSnapshotID == "" || suite.DefinitionSnapshotID == definitionSnapshotID {
			out = append(out, suite)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SuiteSlug < out[j].SuiteSlug })
	return out, nil
}

func (s *MemoryStore) CreateBenchmarkRun(_ context.Context, run BenchmarkRun, trials []BenchmarkTrial) (BenchmarkRun, []BenchmarkTrial, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if run.IdempotencyKey != "" {
		key := run.WorkspaceID + "|" + run.FactoryID + "|" + run.IdempotencyKey
		if id, ok := s.idem[key]; ok {
			existing := s.runs[id]
			return existing, s.trialsForRunLocked(id), true, nil
		}
		s.idem[key] = run.ID
	}
	if run.CreatedAt.IsZero() {
		run.CreatedAt = time.Now().UTC()
	}
	s.runs[run.ID] = run
	s.runOrder = append(s.runOrder, run.ID)
	for _, t := range trials {
		if t.CreatedAt.IsZero() {
			t.CreatedAt = run.CreatedAt
		}
		s.trials[t.ID] = t
		s.trialOrder = append(s.trialOrder, t.ID)
	}
	return run, trials, false, nil
}

func (s *MemoryStore) trialsForRunLocked(runID string) []BenchmarkTrial {
	out := []BenchmarkTrial{}
	for _, id := range s.trialOrder {
		t := s.trials[id]
		if t.BenchmarkRunID == runID {
			out = append(out, t)
		}
	}
	return out
}

func (s *MemoryStore) GetBenchmarkRun(_ context.Context, id string) (BenchmarkRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.runs[id]
	if !ok {
		return BenchmarkRun{}, ErrNotFound
	}
	return r, nil
}

func (s *MemoryStore) ListBenchmarkRuns(_ context.Context, factoryID string, limit int) ([]BenchmarkRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	out := []BenchmarkRun{}
	for i := len(s.runOrder) - 1; i >= 0; i-- {
		r := s.runs[s.runOrder[i]]
		if factoryID == "" || r.FactoryID == factoryID {
			out = append(out, r)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (s *MemoryStore) ListActiveBenchmarkRuns(_ context.Context, limit int) ([]BenchmarkRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []BenchmarkRun{}
	for _, id := range s.runOrder {
		if r := s.runs[id]; (r.Status == RunQueued || r.Status == RunRunning) && len(out) < limit {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *MemoryStore) ListTrials(_ context.Context, runID, cursor string, limit int) ([]BenchmarkTrial, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	all := s.trialsForRunLocked(runID)
	sort.Slice(all, func(i, j int) bool {
		if all[i].ConfigurationName != all[j].ConfigurationName {
			return all[i].ConfigurationName < all[j].ConfigurationName
		}
		return all[i].ID < all[j].ID
	})
	out := []BenchmarkTrial{}
	var next string
	for _, t := range all {
		if cursor != "" && t.ID <= cursor {
			continue
		}
		if len(out) >= limit {
			next = out[len(out)-1].ID
			break
		}
		out = append(out, t)
	}
	return out, next, nil
}

func (s *MemoryStore) ClaimTrials(_ context.Context, runID string, maxParallel int, now time.Time, limit int) ([]BenchmarkTrial, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	active := 0
	for _, t := range s.trialsForRunLocked(runID) {
		if t.Status == TrialDispatching || t.Status == TrialRunning {
			active++
		}
	}
	out := []BenchmarkTrial{}
	for _, id := range s.trialOrder {
		t := s.trials[id]
		if t.BenchmarkRunID != runID || t.Status != TrialQueued {
			continue
		}
		if active >= maxParallel {
			break
		}
		t.Status = TrialDispatching
		started := now
		t.StartedAt = &started
		s.trials[id] = t
		out = append(out, t)
		active++
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *MemoryStore) SaveTrial(_ context.Context, t BenchmarkTrial) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.trials[t.ID]; !ok {
		return ErrNotFound
	}
	s.trials[t.ID] = t
	return nil
}

func (s *MemoryStore) CancelRun(_ context.Context, runID string, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	run, ok := s.runs[runID]
	if !ok {
		return false, ErrNotFound
	}
	if run.Status == RunCompleted || run.Status == RunFailed || run.Status == RunCancelled {
		return false, nil
	}
	run.Status = RunCancelled
	done := now
	run.CompletedAt = &done
	s.runs[runID] = run
	for id, t := range s.trials {
		if t.BenchmarkRunID != runID {
			continue
		}
		if t.Status == TrialQueued || t.Status == TrialDispatching {
			t.Status = TrialCancelled
			t.CompletedAt = &done
			s.trials[id] = t
		}
	}
	return true, nil
}

func (s *MemoryStore) UpdateRunCosts(_ context.Context, runID string, runCost, judgeCost int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	run, ok := s.runs[runID]
	if !ok {
		return ErrNotFound
	}
	run.RunCostTenths = runCost
	run.JudgeCostTenths = judgeCost
	s.runs[runID] = run
	return nil
}

func (s *MemoryStore) SetRunStatus(_ context.Context, runID, status string, completed bool, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	run, ok := s.runs[runID]
	if !ok {
		return ErrNotFound
	}
	run.Status = status
	if completed {
		run.CompletedAt = &now
	} else if run.StartedAt == nil {
		run.StartedAt = &now
	}
	s.runs[runID] = run
	return nil
}

// IsNotFound reports sentinel ErrNotFound from either store.
func IsNotFound(err error) bool { return strings.Contains(err.Error(), ErrNotFound.Error()) }
