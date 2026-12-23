package definition

import (
	"sort"
	"strings"
)

// BuildSummary produces a deterministic summary of declared values in a Tree (F15 §5).
// It does not resolve inheritance across factory -> workerDefaults -> worker.
func BuildSummary(t *Tree) Summary {
	s := Summary{
		Name:            t.Factory.Name,
		SchemaVersion:   t.Factory.SchemaVersion,
		Workers:         []WorkerSummary{},
		Scorers:         []string{},
		Automations:     []string{},
		Runners:         []string{},
		BenchmarkSuites: []string{},
		Webhooks:        []string{},
		Routers:         []string{},
	}

	workerNames := sortedKeys(t.Workers)
	for _, name := range workerNames {
		w := t.Workers[name]
		role := w.WorkerRole
		if role == "" {
			role = "custom"
		}
		ws := WorkerSummary{
			Name:   w.Name,
			Role:   role,
			Runner: w.Runner,
			Model:  w.Model,
			Skills: append([]string{}, w.Skills...),
		}
		sort.Strings(ws.Skills)
		if ws.Skills == nil {
			ws.Skills = []string{}
		}
		if w.XAegis != nil {
			if eng, ok := w.XAegis["engine"].(string); ok {
				ws.Engine = eng
			}
			if prof, ok := w.XAegis["profile"].(string); ok {
				ws.Profile = prof
			}
			if ws.Model == "" {
				if m, ok := w.XAegis["model"].(string); ok {
					ws.Model = m
				}
			}
		}
		s.Workers = append(s.Workers, ws)
	}

	if t.Factory.Blueprint != nil {
		bp := t.Factory.Blueprint
		bs := &BlueprintSummary{
			Worker: bp.Worker,
			Start:  []string{},
			Stages: []string{},
		}
		if bp.Start != nil {
			bs.Start = bp.Start.To.Targets()
		}
		for name := range bp.Stages {
			bs.Stages = append(bs.Stages, name)
		}
		sort.Strings(bs.Stages)
		s.Blueprint = bs
	}

	for _, slug := range sortedKeys(t.Scorers) {
		name := t.Scorers[slug].Name
		if strings.TrimSpace(name) == "" {
			name = slug
		}
		s.Scorers = append(s.Scorers, name)
	}
	sort.Strings(s.Scorers)

	s.Automations = sortedKeys(t.Automations)
	s.Runners = sortedKeys(t.Runners)
	for _, slug := range sortedKeys(t.BenchmarkSuites) {
		name := t.BenchmarkSuites[slug].Name
		if strings.TrimSpace(name) == "" {
			name = slug
		}
		s.BenchmarkSuites = append(s.BenchmarkSuites, name)
	}
	sort.Strings(s.BenchmarkSuites)
	s.Webhooks = sortedKeys(t.Webhooks)
	s.Routers = sortedKeys(t.Routers)

	return s
}

func sortedKeys[V any](m map[string]V) []string {
	if len(m) == 0 {
		return []string{}
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
