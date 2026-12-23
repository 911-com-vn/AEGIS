package definition

import (
	"fmt"
	"strings"
)

// validateRefs implements L3 reference validation (E04xx) and unused stage prompt warnings (W0302).
func validateRefs(t *Tree) []Diagnostic {
	var diags []Diagnostic

	// Collect all blueprint stage names for cross-resource references.
	allStages := make(map[string]bool)
	if t.Factory.Blueprint != nil && len(t.Factory.Blueprint.Stages) > 0 {
		collectStageNames(t.Factory.Blueprint.Stages, allStages)
	}

	// Track declared repositories (owner/name and optional codeForge:owner/name).
	declaredRepos := make(map[string]bool, len(t.Factory.Repositories)*2)
	for _, r := range t.Factory.Repositories {
		key := r.Owner + "/" + r.Name
		declaredRepos[key] = true
		if r.CodeForge != "" {
			declaredRepos[r.CodeForge+":"+key] = true
		}
	}

	// Track used stage prompt files for W0302_STAGE_PROMPT_UNUSED.
	usedStagePrompts := make(map[string]bool)

	// 1. Imports and top-level extends (v1: validate shape, reject resolution with E0410_IMPORT_UNRESOLVED).
	for _, alias := range sortedKeys(t.Imports) {
		imp := t.Imports[alias]
		diags = append(diags, newError(ErrImportUnresolved, imp.Path, 1, 1, "", fmt.Sprintf("shared-component import %q is not resolved in F15 v1 (deferred to F15b)", alias)))
	}
	if t.Factory.Extends != nil {
		line, col := lookupKeyPos(t.factoryDoc, "/extends")
		diags = append(diags, newError(ErrImportUnresolved, "factory.yaml", line, col, "/extends", "factory extends is not resolved in F15 v1 (deferred to F15b)"))
	}

	// 2. Worker / runner / router defaults in factory.yaml.
	checkRunnerRef := func(doc *parsedDoc, ptr, runner string) {
		if runner == "" {
			return
		}
		if isSharedRef(runner) {
			line, col := lookupNodePos(doc, ptr)
			diags = append(diags, newError(ErrImportUnresolved, doc.Path, line, col, ptr, fmt.Sprintf("shared runner reference %q is not resolved in F15 v1", runner)))
			return
		}
		if _, ok := t.Runners[runner]; !ok {
			line, col := lookupNodePos(doc, ptr)
			diags = append(diags, newError(ErrRefRunnerMissing, doc.Path, line, col, ptr, fmt.Sprintf("runner %q does not exist in runners/", runner)))
		}
	}

	checkRouterModelRef := func(doc *parsedDoc, ptr, model string) {
		if !strings.HasPrefix(model, "router:") {
			return
		}
		target := strings.TrimPrefix(model, "router:")
		if isSharedRef(target) {
			line, col := lookupNodePos(doc, ptr)
			diags = append(diags, newError(ErrImportUnresolved, doc.Path, line, col, ptr, fmt.Sprintf("shared router reference %q is not resolved in F15 v1", model)))
			return
		}
		if _, ok := t.Routers[target]; !ok {
			line, col := lookupNodePos(doc, ptr)
			diags = append(diags, newError(ErrRefRouterMissing, doc.Path, line, col, ptr, fmt.Sprintf("router %q does not exist in routers/", target)))
		}
	}

	checkWorkerRef := func(doc *parsedDoc, ptr, worker string) {
		if worker == "" {
			return
		}
		if isSharedRef(worker) {
			line, col := lookupNodePos(doc, ptr)
			diags = append(diags, newError(ErrImportUnresolved, doc.Path, line, col, ptr, fmt.Sprintf("shared worker reference %q is not resolved in F15 v1", worker)))
			return
		}
		if _, ok := t.Workers[worker]; !ok {
			line, col := lookupNodePos(doc, ptr)
			diags = append(diags, newError(ErrRefWorkerMissing, doc.Path, line, col, ptr, fmt.Sprintf("worker %q does not exist", worker)))
		}
	}

	checkRequiredRepos := func(doc *parsedDoc, basePtr string, repos []RepoRef) {
		for i, repo := range repos {
			key := repo.Owner + "/" + repo.Name
			if repo.CodeForge != "" {
				key = repo.CodeForge + ":" + key
			}
			if !declaredRepos[key] {
				ptr := fmt.Sprintf("%s/%d", basePtr, i)
				line, col := lookupNodePos(doc, ptr)
				diags = append(diags, newError(ErrRefRepoNotDeclared, doc.Path, line, col, ptr, fmt.Sprintf("repository %q is not declared in factory.yaml repositories", key)))
			}
		}
	}

	if t.Factory.WorkerDefaults != nil {
		checkRunnerRef(t.factoryDoc, "/workerDefaults/runner", t.Factory.WorkerDefaults.Runner)
		checkRouterModelRef(t.factoryDoc, "/workerDefaults/model", t.Factory.WorkerDefaults.Model)
		if m, ok := t.Factory.WorkerDefaults.XAegis["model"].(string); ok {
			checkRouterModelRef(t.factoryDoc, "/workerDefaults/x-aegis/model", m)
		}
	}
	if t.Factory.AgentDefaults != nil {
		checkRunnerRef(t.factoryDoc, "/agentDefaults/runner", t.Factory.AgentDefaults.Runner)
		checkRouterModelRef(t.factoryDoc, "/agentDefaults/model", t.Factory.AgentDefaults.Model)
		if m, ok := t.Factory.AgentDefaults.XAegis["model"].(string); ok {
			checkRouterModelRef(t.factoryDoc, "/agentDefaults/x-aegis/model", m)
		}
	}
	if t.Factory.ScorerDefaults != nil {
		checkRunnerRef(t.factoryDoc, "/scorerDefaults/runner", t.Factory.ScorerDefaults.Runner)
		checkRouterModelRef(t.factoryDoc, "/scorerDefaults/model", t.Factory.ScorerDefaults.Model)
	}

	// 3. Blueprint references.
	if bp := t.Factory.Blueprint; bp != nil {
		if bp.Extends != nil {
			line, col := lookupKeyPos(t.factoryDoc, "/blueprint/extends")
			diags = append(diags, newError(ErrImportUnresolved, "factory.yaml", line, col, "/blueprint/extends", "blueprint extends is not resolved in F15 v1 (deferred to F15b)"))
		} else {
			checkWorkerRef(t.factoryDoc, "/blueprint/worker", bp.Worker)
		}
		diags = append(diags, validateBlueprintStageRefs(t, t.factoryDoc, "/blueprint/stages", bp.Stages, usedStagePrompts, checkWorkerRef)...)
	}

	// 4. Workers references.
	for _, name := range sortedKeys(t.Workers) {
		w := t.Workers[name]
		doc := t.workerDocs[name]
		if doc == nil {
			continue
		}
		if w.Extends != nil {
			line, col := lookupKeyPos(doc, "/extends")
			diags = append(diags, newError(ErrImportUnresolved, w.Path, line, col, "/extends", "worker extends is not resolved in F15 v1 (deferred to F15b)"))
		}
		checkRunnerRef(doc, "/runner", w.Runner)
		checkRouterModelRef(doc, "/model", w.Model)
		if m, ok := w.XAegis["model"].(string); ok {
			checkRouterModelRef(doc, "/x-aegis/model", m)
		}
		checkRequiredRepos(doc, "/requiredRepos", w.RequiredRepos)
		for i, sp := range w.SpawnableBy {
			if _, ok := t.Workers[sp]; !ok {
				ptr := fmt.Sprintf("/spawnableBy/%d", i)
				line, col := lookupNodePos(doc, ptr)
				diags = append(diags, newError(ErrSpawnableByUnknown, w.Path, line, col, ptr, fmt.Sprintf("spawnableBy references unknown worker %q", sp)))
			}
		}
	}

	// 5. Runners extends.
	for _, name := range sortedKeys(t.Runners) {
		r := t.Runners[name]
		doc := t.runnerDocs[name]
		if doc != nil && r.Extends != nil {
			line, col := lookupKeyPos(doc, "/extends")
			diags = append(diags, newError(ErrImportUnresolved, r.Path, line, col, "/extends", "runner extends is not resolved in F15 v1 (deferred to F15b)"))
		}
	}

	// 6. Automations references.
	for _, name := range sortedKeys(t.Automations) {
		a := t.Automations[name]
		doc := t.automationDocs[name]
		if doc == nil {
			continue
		}
		if a.Extends != nil {
			line, col := lookupKeyPos(doc, "/extends")
			diags = append(diags, newError(ErrImportUnresolved, a.Path, line, col, "/extends", "automation extends is not resolved in F15 v1 (deferred to F15b)"))
		}
		checkWorkerRef(doc, "/worker", a.Worker)
		if a.Stage != "" {
			if t.Factory.Blueprint == nil || !allStages[a.Stage] {
				line, col := lookupNodePos(doc, "/stage")
				diags = append(diags, newError(ErrRefStageMissing, a.Path, line, col, "/stage", fmt.Sprintf("automation stage %q does not exist in blueprint", a.Stage)))
			}
		}
		checkRunnerRef(doc, "/runner", a.Runner)
		checkRouterModelRef(doc, "/model", a.Model)
		checkRequiredRepos(doc, "/requiredRepos", a.RequiredRepos)
	}

	// 7. Scorers references.
	for _, slug := range sortedKeys(t.Scorers) {
		sc := t.Scorers[slug]
		doc := t.scorerDocs[slug]
		if doc == nil {
			continue
		}
		if sc.Extends != nil {
			line, col := lookupKeyPos(doc, "/extends")
			diags = append(diags, newError(ErrImportUnresolved, sc.Path, line, col, "/extends", "scorer extends is not resolved in F15 v1 (deferred to F15b)"))
		}
		checkRunnerRef(doc, "/runner", sc.Runner)
		checkRouterModelRef(doc, "/model", sc.Model)
		if m, ok := sc.XAegis["model"].(string); ok {
			checkRouterModelRef(doc, "/x-aegis/model", m)
		}
		for i, wName := range sc.Workers {
			ptr := fmt.Sprintf("/workers/%d", i)
			if isSharedRef(wName) {
				line, col := lookupNodePos(doc, ptr)
				diags = append(diags, newError(ErrImportUnresolved, sc.Path, line, col, ptr, fmt.Sprintf("shared worker reference %q is not resolved in F15 v1", wName)))
			} else if _, ok := t.Workers[wName]; !ok {
				line, col := lookupNodePos(doc, ptr)
				diags = append(diags, newError(ErrRefScorerTarget, sc.Path, line, col, ptr, fmt.Sprintf("scorer references unknown worker %q", wName)))
			}
		}
		for i, stName := range sc.Stages {
			if t.Factory.Blueprint == nil || !allStages[stName] {
				ptr := fmt.Sprintf("/stages/%d", i)
				line, col := lookupNodePos(doc, ptr)
				diags = append(diags, newError(ErrRefScorerTarget, sc.Path, line, col, ptr, fmt.Sprintf("scorer references unknown blueprint stage %q", stName)))
			}
		}
	}

	// 8. Benchmark suites & tasks 1:1 matching.
	for _, slug := range sortedKeys(t.BenchmarkSuites) {
		suite := t.BenchmarkSuites[slug]
		doc := t.benchmarkSuiteDocs[slug]
		if doc == nil {
			continue
		}
		if suite.Worker != "" {
			checkWorkerRef(doc, "/worker", suite.Worker)
		}
		if suite.Stage != "" {
			if t.Factory.Blueprint == nil || !allStages[suite.Stage] {
				line, col := lookupNodePos(doc, "/stage")
				diags = append(diags, newError(ErrRefStageMissing, suite.Path, line, col, "/stage", fmt.Sprintf("benchmark stage %q does not exist in blueprint", suite.Stage)))
			}
		}
		if suite.CorrectnessScorer != nil {
			checkRunnerRef(doc, "/correctnessScorer/runner", suite.CorrectnessScorer.Runner)
			checkRouterModelRef(doc, "/correctnessScorer/model", suite.CorrectnessScorer.Model)
		}
		for ci, cfg := range suite.Configurations {
			for wi, wo := range cfg.Workers {
				ptr := fmt.Sprintf("/configurations/%d/workers/%d/worker", ci, wi)
				checkWorkerRef(doc, ptr, wo.Worker)
			}
		}
		// 1:1 check between suite.tasks[] and files in benchmarks/<suite>/tasks/*.yaml
		declared := make(map[string]bool, len(suite.Tasks))
		for i, ts := range suite.Tasks {
			declared[ts] = true
			if _, ok := suite.TaskDefs[ts]; !ok {
				ptr := fmt.Sprintf("/tasks/%d", i)
				line, col := lookupNodePos(doc, ptr)
				diags = append(diags, newError(ErrBenchmarkTaskSet, suite.Path, line, col, ptr, fmt.Sprintf("benchmark task %q listed in suite.yaml has no matching tasks/%s.yaml file", ts, ts)))
			}
		}
		for _, ts := range sortedKeys(suite.TaskDefs) {
			if !declared[ts] {
				task := suite.TaskDefs[ts]
				diags = append(diags, newError(ErrBenchmarkTaskSet, task.Path, 1, 1, "", fmt.Sprintf("benchmark task file %q is not listed in suite.yaml tasks[]", ts)))
			}
		}
	}

	// 9. Warn about unused stage prompt files (W0302_STAGE_PROMPT_UNUSED).
	for _, p := range sortedKeys(t.StagePrompts) {
		if !usedStagePrompts[p] {
			diags = append(diags, newWarning(WarnStagePromptUnused, p, 1, 1, "", "stage prompt file is not referenced by any blueprint stage"))
		}
	}

	return diags
}

func validateBlueprintStageRefs(
	t *Tree,
	doc *parsedDoc,
	basePtr string,
	stages map[string]BlueprintStage,
	usedPrompts map[string]bool,
	checkWorkerRef func(doc *parsedDoc, ptr, worker string),
) []Diagnostic {
	var diags []Diagnostic
	for _, name := range sortedKeys(stages) {
		st := stages[name]
		stPtr := basePtr + "/" + escapeJSONPointer(name)
		if st.Extends != nil {
			line, col := lookupKeyPos(doc, stPtr+"/extends")
			diags = append(diags, newError(ErrImportUnresolved, doc.Path, line, col, stPtr+"/extends", "stage extends is not resolved in F15 v1 (deferred to F15b)"))
		} else {
			checkWorkerRef(doc, stPtr+"/worker", st.Worker)
		}
		if st.Prompt != nil && st.Prompt.File != "" {
			fp := st.Prompt.File
			ptr := stPtr + "/prompt/file"
			if errMsg := checkSafePath(fp); errMsg != "" {
				line, col := lookupNodePos(doc, ptr)
				diags = append(diags, newError(ErrStagePromptFile, doc.Path, line, col, ptr, fmt.Sprintf("unsafe stage prompt file path %q: %s", fp, errMsg)))
			} else if f, ok := t.filesByPath[fp]; !ok {
				line, col := lookupNodePos(doc, ptr)
				diags = append(diags, newError(ErrStagePromptFile, doc.Path, line, col, ptr, fmt.Sprintf("stage prompt file %q does not exist", fp)))
			} else {
				usedPrompts[fp] = true
				if isBlank(f.Content) {
					line, col := lookupNodePos(doc, ptr)
					diags = append(diags, newError(ErrStagePromptMissing, doc.Path, line, col, ptr, fmt.Sprintf("stage prompt file %q is empty", fp)))
				}
			}
		}
		if len(st.Stages) > 0 {
			diags = append(diags, validateBlueprintStageRefs(t, doc, stPtr+"/stages", st.Stages, usedPrompts, checkWorkerRef)...)
		}
	}
	return diags
}

func collectStageNames(stages map[string]BlueprintStage, out map[string]bool) {
	for name, st := range stages {
		out[name] = true
		if len(st.Stages) > 0 {
			collectStageNames(st.Stages, out)
		}
	}
}

func isSharedRef(ref string) bool {
	return strings.Contains(ref, "/")
}
