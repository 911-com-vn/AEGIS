package blueprint

import (
	"fmt"
	"sort"
	"strings"

	"github.com/aegis/aegis/internal/factory/definition"
	"gopkg.in/yaml.v3"
)

// CodeBlueprintInvalid is the compile failure code of design §11.
const CodeBlueprintInvalid = "blueprint_invalid"

// defaultPromptOfSynthesizedStage is the prompt of the synthesized leaf used
// when a factory declares no blueprint at all (design §5.1).
const defaultPromptOfSynthesizedStage = "respond to the request using foreman instructions"

// defaultWorkerOfSynthesizedStage is the worker of the synthesized leaf.
const defaultWorkerOfSynthesizedStage = "foreman"

// Compile turns one immutable F15 snapshot into the F16 runtime graph.
//
// The definition is read with definition.Parse (same engine as the F15
// validator), but the gate order comes from the YAML document order, never
// from the JSONB map order of the snapshot.
func Compile(snap definition.Snapshot) (*Compiled, error) {
	src := SnapshotSource{Files: snap.Files}

	tree, diags := definition.Parse(src.Files)
	if tree == nil {
		return nil, &CompileError{Code: CodeBlueprintInvalid, Message: "definition snapshot cannot be parsed"}
	}
	for _, d := range diags {
		if d.Severity == definition.SeverityError {
			return nil, &CompileError{
				Code:    CodeBlueprintInvalid,
				Message: fmt.Sprintf("%s: %s", d.Path, d.Message),
			}
		}
	}

	order, err := gateOrder(src)
	if err != nil {
		return nil, err
	}

	bp := tree.Factory.Blueprint
	if bp == nil {
		// No blueprint at all: synthesize one leaf stage (design §5.1).
		return synthesizedBlueprint(), nil
	}

	var startEdges []Edge
	if bp.Start != nil {
		startEdges = edgesOf(bp.Start.To)
	}

	compiled, err := compileScope(src, order, bp.Worker, bp.Start, bp.Stages, nil, tree.Workers)
	if err != nil {
		return nil, err
	}
	compiled.Start = startEdges
	return compiled, nil
}

// synthesizedBlueprint is the fallback graph of a factory without a blueprint.
func synthesizedBlueprint() *Compiled {
	return &Compiled{
		Worker: defaultWorkerOfSynthesizedStage,
		Start:  []Edge{{Target: "respond", Index: 0}},
		Stages: map[string]StageSpec{
			"respond": {
				Name:   "respond",
				Worker: defaultWorkerOfSynthesizedStage,
				Prompt: defaultPromptOfSynthesizedStage,
				To:     []Edge{{Target: "end", Index: 0}},
			},
		},
		GateOrder: map[string][]string{},
	}
}

// compileScope compiles one blueprint scope (root or inline nested group).
func compileScope(src SnapshotSource, order map[string][]string, worker string, start *definition.BlueprintStart, stages map[string]definition.BlueprintStage, scopePath []string, workers map[string]definition.Worker) (*Compiled, error) {
	out := &Compiled{
		Worker:    worker,
		Stages:    map[string]StageSpec{},
		GateOrder: map[string][]string{},
		ScopePath: append([]string(nil), scopePath...),
	}
	if start != nil {
		out.Start = edgesOf(start.To)
	}

	for _, name := range sortedStageNames(stages) {
		st := stages[name]
		if st.Worker == "" {
			st.Worker = worker
		}

		spec := StageSpec{
			Name:           name,
			Worker:         st.Worker,
			Inputs:         splitProse(st.Inputs),
			Outputs:        splitProse(st.Outputs),
			To:             edgesOf(st.To),
			ScopePath:      append([]string(nil), scopePath...),
			TaskClass:      xaegisString(st.XAegis, "taskClass"),
			Complexity:     xaegisString(st.XAegis, "complexity"),
			VerifyCommands: xaegisStringSlice(st.XAegis, "verifyCommands"),
			ForbiddenPaths: xaegisStringSlice(st.XAegis, "forbiddenPaths"),
			ContextMode:    xaegisString(st.XAegis, "contextMode"),

			ProveTestCommand: xaegisString(st.XAegis, "proveTestCommand"),
		}
		spec.ProveRedGreen, _ = st.XAegis["proveRedGreen"].(bool)
		spec.RiskSort, _ = st.XAegis["riskSort"].(bool)
		if v, ok := st.XAegis["riskShadowMode"].(bool); ok {
			spec.RiskShadowMode = &v
		}
		if spec.ContextMode == "" {
			if w, ok := workers[st.Worker]; ok {
				spec.ContextMode = xaegisString(w.XAegis, "contextMode")
			}
		}
		if n, ok := number(st.XAegis["maxEntries"]); ok {
			spec.MaxEntries = int(n)
		}
		if n, ok := number(st.XAegis["verifyTimeoutSec"]); ok {
			spec.VerifyTimeoutSec = int(n)
		}
		if n, ok := number(st.XAegis["maxAddedLines"]); ok {
			spec.MaxAddedLines = int(n)
		}
		if n, ok := number(st.XAegis["bestOf"]); ok {
			spec.BestOf = int(n)
		}
		spec.BestOfWhenComplexity = xaegisString(st.XAegis, "bestOfWhenComplexity")

		if st.Prompt != nil {
			if st.Prompt.File != "" {
				content, ok := src.Content(st.Prompt.File)
				if !ok {
					return nil, &CompileError{
						Code:    CodeBlueprintInvalid,
						Message: fmt.Sprintf("stage %q prompt file %q is missing from the snapshot", name, st.Prompt.File),
					}
				}
				spec.Prompt = content
			} else {
				spec.Prompt = st.Prompt.Inline
			}
		}

		// Gates keep the YAML declaration order (design §5.4).
		gateNames, ok := order[name]
		if !ok {
			gateNames = sortedGateNames(st.Gates)
		}
		for _, gateName := range gateNames {
			gate, ok := st.Gates[gateName]
			if !ok {
				continue
			}
			gs := GateSpec{
				Name:               gateName,
				When:               gate.When,
				Prompt:             gate.Prompt,
				Outputs:            gate.Outputs,
				OnApprove:          xaegisString(gate.XAegis, "onApprove"),
				OnChangesRequested: xaegisString(gate.XAegis, "onChangesRequested"),
			}
			if err := validateGateTarget(gs, stages); err != nil {
				return nil, err
			}
			spec.Gates = append(spec.Gates, gs)
		}
		if len(spec.Gates) > 0 {
			out.GateOrder[name] = append([]string(nil), gateNames...)
		}

		// An inline nested scope: the stage has start+stages and no prompt.
		if len(st.Stages) > 0 {
			spec.IsGroup = true
			nested, err := compileScope(src, order, st.Worker, st.Start, st.Stages, append(append([]string(nil), scopePath...), name), workers)
			if err != nil {
				return nil, err
			}
			spec.Scope = nested
		}

		out.Stages[name] = spec
	}
	return out, nil
}

// validateGateTarget checks the x-aegis gate targets: they must be a sibling
// stage of the same scope or the end of the scope (design §5.4, §6).
func validateGateTarget(gate GateSpec, siblings map[string]definition.BlueprintStage) error {
	for _, target := range []struct {
		name  string
		value string
	}{
		{"onApprove", gate.OnApprove},
		{"onChangesRequested", gate.OnChangesRequested},
	} {
		if target.value == "" {
			continue
		}
		if target.value == "end" {
			continue
		}
		if _, ok := siblings[target.value]; !ok {
			return &CompileError{
				Code: CodeBlueprintInvalid,
				Message: fmt.Sprintf("gate %q x-aegis.%s target %q is neither a sibling stage nor \"end\"",
					gate.Name, target.name, target.value),
			}
		}
	}
	return nil
}

// edgesOf converts the OFS edge union into the ordered runtime edges.
func edgesOf(e definition.BlueprintEdges) []Edge {
	if e.Single != "" {
		return []Edge{{Target: e.Single, Index: 0}}
	}
	out := make([]Edge, 0, len(e.Conditional))
	for i, c := range e.Conditional {
		out = append(out, Edge{Target: c.Stage, When: c.When, Index: i, If: conditionOf(c.XAegis)})
	}
	return out
}

// xaegisString reads one string key of an x-aegis block.
func xaegisString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

func xaegisStringSlice(m map[string]any, key string) []string {
	if m == nil {
		return nil
	}
	raw, ok := m[key].([]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// splitProse turns a prose block into its non-empty lines.
func splitProse(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	var out []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func sortedStageNames(stages map[string]definition.BlueprintStage) []string {
	out := make([]string, 0, len(stages))
	for name := range stages {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func sortedGateNames(gates map[string]definition.BlueprintGate) []string {
	out := make([]string, 0, len(gates))
	for name := range gates {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// Content returns the content of one snapshot file by its factory-relative path.
func (s SnapshotSource) Content(path string) (string, bool) {
	for _, f := range s.Files {
		if f.Path == path {
			return f.Content, true
		}
	}
	return "", false
}

// gateOrder reads the gate declaration order of every stage straight from the
// YAML document. The snapshot JSONB stores the gates as a map, so the map
// order is random; the document order is the contract (design §5.4).
func gateOrder(src SnapshotSource) (map[string][]string, error) {
	raw, ok := src.Content("factory.yaml")
	if !ok {
		return nil, nil
	}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(raw), &doc); err != nil {
		return nil, &CompileError{
			Code:    CodeBlueprintInvalid,
			Message: "factory.yaml is not valid YAML: " + err.Error(),
		}
	}
	root := &doc
	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
		root = doc.Content[0]
	}
	if root.Kind != yaml.MappingNode {
		return nil, nil
	}
	bp := yamlMapValue(root, "blueprint")
	if bp == nil || bp.Kind != yaml.MappingNode {
		return nil, nil
	}
	order := map[string][]string{}
	collectGateOrder(bp, order)
	return order, nil
}

// collectGateOrder walks one scope node and its nested scopes.
func collectGateOrder(scope *yaml.Node, order map[string][]string) {
	stages := yamlMapValue(scope, "stages")
	if stages == nil || stages.Kind != yaml.MappingNode {
		return
	}
	for i := 0; i+1 < len(stages.Content); i += 2 {
		name := stages.Content[i].Value
		val := stages.Content[i+1]
		if val.Kind != yaml.MappingNode {
			continue
		}
		if gates := yamlMapValue(val, "gates"); gates != nil && gates.Kind == yaml.MappingNode {
			names := make([]string, 0, len(gates.Content)/2)
			for j := 0; j+1 < len(gates.Content); j += 2 {
				names = append(names, gates.Content[j].Value)
			}
			order[name] = names
		}
		// A nested scope declares its stages under the stage node.
		if sub := yamlMapValue(val, "stages"); sub != nil && sub.Kind == yaml.MappingNode {
			collectGateOrder(val, order)
		}
	}
}

// yamlMapValue returns the value node of one mapping key.
func yamlMapValue(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}
