// Package plan describes what a factory would do without running it.
package plan

import (
	"context"
	"fmt"
	"slices"
	"sort"

	"github.com/aegis/aegis/internal/factory/blueprint"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/workitem"
)

// Resolver resolves a stage as a dispatch would, without recording anything.
type Resolver interface {
	Preview(ctx context.Context, req workitem.StageRequest) (workitem.PreparedInvocation, error)
}

// Matcher returns an error when no online node could take such a run.
type Matcher func(labels []string, engine, isolation string) error

// Agent is who would do a turn and what it needs.
type Agent struct {
	Worker       string   `json:"worker"`
	Engine       string   `json:"engine,omitempty"`
	Model        string   `json:"model,omitempty"`
	RunnerLabels []string `json:"runner_labels,omitempty"`
	Isolation    string   `json:"isolation,omitempty"`
}

// Edge is one way out of a stage.
type Edge struct {
	To   string               `json:"to"`
	When string               `json:"when,omitempty"`
	If   *blueprint.Condition `json:"if,omitempty"`
}

// Stage is one stage of the blueprint; Path names the groups around it.
type Stage struct {
	Path  string   `json:"path"`
	Group bool     `json:"group,omitempty"`
	Gates []string `json:"gates,omitempty"`
	Next  []Edge   `json:"next,omitempty"`
	Agent *Agent   `json:"agent,omitempty"`
}

// Plan is the result of a dry run.
type Plan struct {
	Start  []Edge  `json:"start"`
	Stages []Stage `json:"stages"`
	// Foreman is set when some choice would take a foreman turn.
	Foreman  *Agent   `json:"foreman,omitempty"`
	Warnings []string `json:"warnings"`
}

// Build walks the blueprint of a snapshot. It never enqueues and never writes.
func Build(ctx context.Context, snap definition.Snapshot, resolver Resolver, match Matcher) (Plan, error) {
	compiled, err := blueprint.Compile(snap)
	if err != nil {
		return Plan{}, err
	}
	b := builder{ctx: ctx, snap: snap, resolver: resolver, match: match, plan: Plan{Warnings: []string{}}}
	b.plan.Start = edges(compiled.Start)
	needsForeman := len(compiled.Start) > 1 || (len(compiled.Start) == 1 && compiled.Start[0].When != "")
	needsForeman = b.scope(compiled, "") || needsForeman
	if needsForeman {
		worker := compiled.Worker
		if worker == "" {
			worker = "foreman"
		}
		b.plan.Foreman = b.agent("foreman turn", blueprint.StageSpec{Name: "foreman", Worker: worker, Prompt: "Choose the next step."})
	}
	return b.plan, nil
}

type builder struct {
	ctx      context.Context
	snap     definition.Snapshot
	resolver Resolver
	match    Matcher
	plan     Plan
}

func (b *builder) scope(c *blueprint.Compiled, prefix string) (needsForeman bool) {
	names := make([]string, 0, len(c.Stages))
	for name := range c.Stages {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		st := c.Stages[name]
		out := Stage{Path: prefix + name, Group: st.IsGroup, Next: edges(st.To)}
		for _, g := range st.Gates {
			out.Gates = append(out.Gates, g.Name)
			needsForeman = needsForeman || g.When != ""
		}
		// An edge without a data condition is the foreman's to judge.
		needsForeman = needsForeman || slices.ContainsFunc(st.To, func(e blueprint.Edge) bool {
			return e.When != "" && e.If == nil
		})
		if !st.IsGroup {
			out.Agent = b.agent(out.Path, st)
		}
		b.plan.Stages = append(b.plan.Stages, out)
		if st.IsGroup && st.Scope != nil {
			needsForeman = b.scope(st.Scope, out.Path+"/") || needsForeman
		}
	}
	return needsForeman
}

// agent resolves one turn and records why it could not run.
func (b *builder) agent(where string, st blueprint.StageSpec) *Agent {
	worker := st.Worker
	if worker == "" {
		worker = "foreman"
	}
	prep, err := b.resolver.Preview(b.ctx, workitem.StageRequest{
		WorkItem: workitem.WorkItem{ID: "wi_dryrun", WorkspaceID: b.snap.WorkspaceID, FactoryID: b.snap.FactoryID, Title: "Dry run"},
		Snapshot: b.snap, StageName: st.Name, StageSpec: st, Attempt: 1, TaskClass: st.TaskClass,
		Context: map[string]any{},
	})
	if err != nil {
		b.plan.Warnings = append(b.plan.Warnings, fmt.Sprintf("%s: %v", where, err))
		return &Agent{Worker: worker}
	}
	a := &Agent{Worker: worker, Engine: prep.Engine, Model: prep.Model, RunnerLabels: prep.RunnerLabels, Isolation: prep.Isolation}
	if b.match != nil {
		if err := b.match(prep.RunnerLabels, prep.Engine, prep.Isolation); err != nil {
			b.plan.Warnings = append(b.plan.Warnings, fmt.Sprintf("%s: no online node can run engine %q with labels %v: %v", where, prep.Engine, prep.RunnerLabels, err))
		}
	}
	return a
}

func edges(in []blueprint.Edge) []Edge {
	out := make([]Edge, 0, len(in))
	for _, e := range in {
		out = append(out, Edge{To: e.Target, When: e.When, If: e.If})
	}
	return out
}
