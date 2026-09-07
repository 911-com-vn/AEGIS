// Package queue (fair_share.go): 3-level fair-share scheduler
// (dept → workspace → principal) with anti-starvation.
package queue

import (
	"errors"
	"sort"
	"sync"
	"time"
)

// FairShareConfig controls the 3-level fair-share scheduler.
type FairShareConfig struct {
	DeptWeight             map[string]int      // weight per dept_id (default 1)
	WorkspacesPerDept      map[string][]string // dept -> ordered workspaces
	PrincipalsPerWorkspace map[string][]string // workspace -> ordered principals
	AntiStarvationAfter    time.Duration       // bump priority if (dept,ws,principal) waits longer
}

// FairShare maintains weighted RR (level 1) + RR (levels 2/3) state.
type FairShare struct {
	cfg FairShareConfig

	mu sync.Mutex
	// last-picked timestamp per chosen (dept, ws, principal) tuple
	lastSeen map[threeTuple]time.Time
	// level 1: WRR running score per dept
	cursorL1 map[string]int // dept -> running WRR score
	// level 2: RR cursor per dept (next workspace index)
	cursorL2 map[string]int // dept -> next-ws index
	// level 3: RR cursor per workspace (next principal index)
	cursorL3 map[string]int // workspace -> next-principal index
}

type threeTuple struct{ A, B, C string }

// NewFairShare constructs a FairShare.
func NewFairShare(cfg FairShareConfig) *FairShare {
	if cfg.DeptWeight == nil {
		cfg.DeptWeight = map[string]int{}
	}
	if cfg.WorkspacesPerDept == nil {
		cfg.WorkspacesPerDept = map[string][]string{}
	}
	if cfg.PrincipalsPerWorkspace == nil {
		cfg.PrincipalsPerWorkspace = map[string][]string{}
	}
	return &FairShare{
		cfg:      cfg,
		lastSeen: map[threeTuple]time.Time{},
		cursorL1: map[string]int{},
		cursorL2: map[string]int{},
		cursorL3: map[string]int{},
	}
}

// Pick returns the next lane key from the scheduler's configured state.
// The request's identity (dept, ws, principal) is used ONLY for the
// anti-starvation fast path (same (dept, ws, principal) waiting longer
// than AntiStarvationAfter). The main selection cycles through configured
// depts/workspaces/principals independently of who is asking — this is
// "fair-share across the cluster", not "per-request fair-service".
//
// The chosen tuple (dept, workspace, principal) is fully computed internally;
// this method exposes only the dept for callers that want one key.
//
// Selection order per spec §7.3 / F2 design D6:
//
//  1. Anti-starvation: if (dept, ws, principal) is already in lastSeen
//     and waited longer than AntiStarvationAfter, force that pick.
//  2. Level 1: WRR across configured depts.
//  3. Level 2: RR across workspaces in the chosen dept.
//  4. Level 3: RR across principals in the chosen workspace.
func (f *FairShare) Pick(dept, ws, principal, nowStr string) (string, error) {
	d, _, _, err := f.pick(dept, ws, principal, nowStr)
	return d, err
}

// PickFull returns the full chosen tuple (dept, workspace, principal).
func (f *FairShare) PickFull(dept, ws, principal, nowStr string) (string, string, string, error) {
	return f.pick(dept, ws, principal, nowStr)
}

func (f *FairShare) pick(dept, ws, principal, nowStr string) (string, string, string, error) {
	now := parseNow(nowStr)
	f.mu.Lock()
	defer f.mu.Unlock()

	tk := threeTuple{dept, ws, principal}

	// Anti-starvation: same (dept, ws, principal) waited longer than
	// AntiStarvationAfter → force that pick to break starvation.
	if f.cfg.AntiStarvationAfter > 0 {
		if last, ok := f.lastSeen[tk]; ok && now.Sub(last) > f.cfg.AntiStarvationAfter {
			f.lastSeen[tk] = now
			return dept, ws, principal, nil
		}
	}

	// Level 1: WRR across configured depts.
	chosenDept := f.pickDeptWeighted()
	// Level 2: RR across workspaces in the chosen dept.
	chosenWs := f.pickWorkspace(chosenDept)
	// Level 3: RR across principals in the chosen workspace.
	chosenPrincipal := f.pickPrincipal(chosenWs)

	f.lastSeen[threeTuple{chosenDept, chosenWs, chosenPrincipal}] = now
	return chosenDept, chosenWs, chosenPrincipal, nil
}

// pickWorkspace rotates through the workspaces configured for the given dept.
func (f *FairShare) pickWorkspace(dept string) string {
	workspaces, ok := f.cfg.WorkspacesPerDept[dept]
	if !ok || len(workspaces) == 0 {
		return ""
	}
	cursor := f.cursorL2[dept]
	ws := workspaces[cursor%len(workspaces)]
	f.cursorL2[dept] = cursor + 1
	return ws
}

// pickPrincipal rotates through the principals configured for the given workspace.
func (f *FairShare) pickPrincipal(ws string) string {
	principals, ok := f.cfg.PrincipalsPerWorkspace[ws]
	if !ok || len(principals) == 0 {
		return ""
	}
	cursor := f.cursorL3[ws]
	p := principals[cursor%len(principals)]
	f.cursorL3[ws] = cursor + 1
	return p
}

// pickDeptWeighted uses Nginx-style smooth weighted round-robin over the
// configured dept weights. Sorted keys ensure deterministic tie-breaking.
func (f *FairShare) pickDeptWeighted() string {
	if len(f.cfg.DeptWeight) == 0 {
		return ""
	}
	type item struct {
		name   string
		weight int
	}
	keys := make([]string, 0, len(f.cfg.DeptWeight))
	for k := range f.cfg.DeptWeight {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	items := make([]item, 0, len(keys))
	for _, k := range keys {
		v := f.cfg.DeptWeight[k]
		if v <= 0 {
			v = 1
		}
		items = append(items, item{k, v})
	}
	total := 0
	for _, it := range items {
		total += it.weight
	}
	if total == 0 {
		return items[0].name
	}
	// Each pick increments every item by its weight, picks the highest-scoring
	// item, then subtracts total from it. Persistent scores across calls
	// produce correct cyclic ratios (e.g. 3:1 → a,a,a,b,a,a,a,b,…).
	var best string
	bestScore := -1 << 31 // smallest int
	for _, it := range items {
		f.cursorL1[it.name] += it.weight
		if f.cursorL1[it.name] > bestScore {
			best = it.name
			bestScore = f.cursorL1[it.name]
		}
	}
	f.cursorL1[best] -= total
	return best
}

func parseNow(s string) time.Time {
	if s == "now" || s == "" {
		return time.Now()
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	return time.Now()
}

// ErrNoCapacity signals that the scheduler cannot accept a task due to
// per-principal concurrency limits.
var ErrNoCapacity = errors.New("no capacity for principal")
