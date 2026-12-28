package workitem

import (
	"errors"
	"sort"
	"sync"
)

var (
	ErrDependencyCycle = errors.New("dependency_cycle")
	ErrSelfDependency  = errors.New("self_dependency")
)

// DependencyGraph tracks directed `work_item -> depends_on` edges with DAG
// cycle prevention and automatic dependent wake calculation (#7).
type DependencyGraph struct {
	mu      sync.RWMutex
	depsOf  map[string]map[string]bool // wi -> set(depends_on)
	waiters map[string]map[string]bool // depends_on -> set(wi)
}

func NewDependencyGraph() *DependencyGraph {
	return &DependencyGraph{
		depsOf:  map[string]map[string]bool{},
		waiters: map[string]map[string]bool{},
	}
}

func (g *DependencyGraph) Add(workItemID, dependsOnID string) error {
	if workItemID == "" || dependsOnID == "" || workItemID == dependsOnID {
		return ErrSelfDependency
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	// Detect cycle: if workItemID is reachable from dependsOnID, adding edge creates a cycle.
	if g.reachableLocked(dependsOnID, workItemID, map[string]bool{}) {
		return ErrDependencyCycle
	}
	if g.depsOf[workItemID] == nil {
		g.depsOf[workItemID] = map[string]bool{}
	}
	if g.waiters[dependsOnID] == nil {
		g.waiters[dependsOnID] = map[string]bool{}
	}
	g.depsOf[workItemID][dependsOnID] = true
	g.waiters[dependsOnID][workItemID] = true
	return nil
}

func (g *DependencyGraph) Remove(workItemID, dependsOnID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if m := g.depsOf[workItemID]; m != nil {
		delete(m, dependsOnID)
	}
	if m := g.waiters[dependsOnID]; m != nil {
		delete(m, workItemID)
	}
}

func (g *DependencyGraph) Dependencies(workItemID string) []string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	var out []string
	for dep := range g.depsOf[workItemID] {
		out = append(out, dep)
	}
	sort.Strings(out)
	return out
}

func (g *DependencyGraph) reachableLocked(from, target string, seen map[string]bool) bool {
	if from == target {
		return true
	}
	if seen[from] {
		return false
	}
	seen[from] = true
	for next := range g.depsOf[from] {
		if g.reachableLocked(next, target, seen) {
			return true
		}
	}
	return false
}

// FindWakeableDependents returns all work items depending on completedID whose
// entire dependency set is now in StateDone (#7 Dependency Wake Recovery).
func (g *DependencyGraph) FindWakeableDependents(completedID string, stateOf func(id string) string) []string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	var wake []string
	for wi := range g.waiters[completedID] {
		allDone := true
		for dep := range g.depsOf[wi] {
			if stateOf(dep) != StateDone {
				allDone = false
				break
			}
		}
		if allDone {
			wake = append(wake, wi)
		}
	}
	sort.Strings(wake)
	return wake
}
