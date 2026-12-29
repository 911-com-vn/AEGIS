package definition

import (
	"fmt"
	"io/fs"
	"regexp"
	"strings"
)

var (
	sha40Re = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)
	// Best-effort secret pattern scanner for W0304_SECRET_LIKE_CONTENT.
	secretPatterns = []*regexp.Regexp{
		regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`),
		regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}\b`),
		regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}\b`),
		regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
		regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{20,}\b`),
	}
)

// Validate runs the full L0 -> L4 pipeline on fsys and returns a deterministic Result.
func Validate(fsys fs.FS, opts Options) (*Result, []Diagnostic) {
	opts = opts.withDefaults()
	tree, loadDiags := loadFS(fsys, opts)
	return validateTree(tree, loadDiags, opts)
}

func validateTree(tree *Tree, initialDiags []Diagnostic, opts Options) (*Result, []Diagnostic) {
	diags := append([]Diagnostic{}, initialDiags...)

	res := &Result{
		ValidatorVersion: ValidatorVersion,
		Diagnostics:      []Diagnostic{},
	}

	if tree != nil {
		res.SchemaVersion = tree.Factory.SchemaVersion
		res.SHA256 = Hash(tree.Files)
		res.Summary = BuildSummary(tree)

		// L2: JSON Schema v0.2.0 validation
		diags = append(diags, validateSchemas(tree)...)

		// L2/L4: x-aegis extension validation (registry + cross-phase + router + self-improvement)
		diags = append(diags, validateXAegis(tree, opts)...)

		// L3: Cross-resource references & unused stage prompts
		diags = append(diags, validateRefs(tree)...)

		// L4: Semantic rules & blueprint graph checks
		diags = append(diags, validateSemantic(tree)...)

		// A skill that no worker could load (E0525).
		if !opts.Stored {
			diags = append(diags, validateSkills(tree)...)
		}
	}

	sorted, truncated := sortAndCapDiagnostics(diags, opts.MaxErrors)
	if sorted == nil {
		sorted = []Diagnostic{}
	}
	res.Diagnostics = sorted
	res.Truncated = truncated
	res.OK = !hasErrors(diags)
	return res, sorted
}

func validateSemantic(t *Tree) []Diagnostic {
	var diags []Diagnostic

	// 1. codeForges > 1 => every repository must declare codeForge (E0510).
	if len(t.Factory.CodeForges) > 1 {
		for i, r := range t.Factory.Repositories {
			if strings.TrimSpace(r.CodeForge) == "" {
				ptr := fmt.Sprintf("/repositories/%d/codeForge", i)
				line, col := lookupNodePos(t.factoryDoc, fmt.Sprintf("/repositories/%d", i))
				diags = append(diags, newError(ErrCodeForgeAmbiguous, "factory.yaml", line, col, ptr, "repository must declare codeForge when codeForges has more than one entry"))
			}
		}
	}

	// 2. model XOR harness checks (E0509).
	if wd := t.Factory.WorkerDefaults; wd != nil && wd.Model != "" && wd.Harness != nil {
		line, col := lookupKeyPos(t.factoryDoc, "/workerDefaults/harness")
		diags = append(diags, newError(ErrModelHarnessXOR, "factory.yaml", line, col, "/workerDefaults/harness", "workerDefaults cannot specify both model and harness"))
	}
	if ad := t.Factory.AgentDefaults; ad != nil && ad.Model != "" && ad.Harness != nil {
		line, col := lookupKeyPos(t.factoryDoc, "/agentDefaults/harness")
		diags = append(diags, newError(ErrModelHarnessXOR, "factory.yaml", line, col, "/agentDefaults/harness", "agentDefaults cannot specify both model and harness"))
	}

	// 3. Foreman count check (E0501).
	foremen := make([]string, 0, 1)
	foremanSet := make(map[string]bool)
	for _, name := range sortedKeys(t.Workers) {
		w := t.Workers[name]
		if w.WorkerRole == "foreman" {
			foremen = append(foremen, name)
			foremanSet[name] = true
		}
		doc := t.workerDocs[name]
		if doc != nil {
			if w.Model != "" && w.Harness != nil {
				line, col := lookupKeyPos(doc, "/harness")
				diags = append(diags, newError(ErrModelHarnessXOR, w.Path, line, col, "/harness", "worker cannot specify both model and harness"))
			}
			// spawnableBy disallowed when factory.yaml declares a blueprint (E0508).
			if w.HasSpawnable && t.Factory.Blueprint != nil {
				line, col := lookupKeyPos(doc, "/spawnableBy")
				diags = append(diags, newError(ErrSpawnableByWithBlueprint, w.Path, line, col, "/spawnableBy", "spawnableBy is disallowed when factory.yaml declares a blueprint"))
			}
		}
	}
	if len(t.Workers) > 0 && len(foremen) != 1 {
		path := "factory.yaml"
		line, col := 1, 1
		if len(foremen) > 1 {
			if w, ok := t.Workers[foremen[1]]; ok {
				path = w.Path
			}
		}
		diags = append(diags, newError(ErrForemanCount, path, line, col, "", fmt.Sprintf("expected exactly 1 worker with workerRole 'foreman', found %d", len(foremen))))
	}

	// 4. Blueprint graph checks (E0502..E0507, E0523).
	if bp := t.Factory.Blueprint; bp != nil && bp.Extends == nil {
		// Root worker must resolve to foreman (E0507).
		if bp.Worker != "" && !isSharedRef(bp.Worker) {
			if _, exists := t.Workers[bp.Worker]; exists && !foremanSet[bp.Worker] {
				line, col := lookupNodePos(t.factoryDoc, "/blueprint/worker")
				diags = append(diags, newError(ErrForemanNotRoot, "factory.yaml", line, col, "/blueprint/worker", fmt.Sprintf("blueprint root worker %q must have workerRole 'foreman'", bp.Worker)))
			}
		}

		// Global stage name uniqueness & forbidden names.
		seenStages := make(map[string]string)
		diags = append(diags, validateBlueprintScope(t.factoryDoc, "/blueprint", bp.Worker, bp.Start, bp.Stages, foremanSet, seenStages, map[string]bool{bp.Worker: true}, false)...)
	}

	// 5. Automations semantic checks (E0509, E0515).
	for _, name := range sortedKeys(t.Automations) {
		a := t.Automations[name]
		doc := t.automationDocs[name]
		if doc == nil {
			continue
		}
		if a.Model != "" && a.Harness != nil {
			line, col := lookupKeyPos(doc, "/harness")
			diags = append(diags, newError(ErrModelHarnessXOR, a.Path, line, col, "/harness", "automation cannot specify both model and harness"))
		}
		if a.Worker != "" && a.Stage != "" {
			line, col := lookupKeyPos(doc, "/stage")
			diags = append(diags, newError(ErrAutomationTarget, a.Path, line, col, "/stage", "automation cannot specify both worker and stage"))
		}
	}

	// 6. Scorers semantic checks (E0511, E0512, E0532, W0305).
	hasFactoryScorerBudget := hasBudgetConfig(t.Factory.XAegis, "scorerBudget") || hasEvalScorerBudget(t.Factory.XAegis)
	seenScorerNames := make(map[string]string)
	for _, slug := range sortedKeys(t.Scorers) {
		sc := t.Scorers[slug]
		doc := t.scorerDocs[slug]
		if doc == nil {
			continue
		}
		if sc.Name != "" {
			if prev, dup := seenScorerNames[sc.Name]; dup {
				line, col := lookupNodePos(doc, "/name")
				diags = append(diags, newError(ErrExtensionShape, sc.Path, line, col, "/name", fmt.Sprintf("duplicate scorer name %q (already used by %s)", sc.Name, prev)))
			} else {
				seenScorerNames[sc.Name] = sc.Path
			}
		}

		if sc.Extends == nil {
			// Exactly one target of workers / stages / scopeMode (E0511).
			targets := 0
			if len(sc.Workers) > 0 {
				targets++
			}
			if len(sc.Stages) > 0 {
				targets++
			}
			if sc.ScopeMode != "" {
				targets++
			}
			if targets != 1 {
				line, col := lookupNodePos(doc, "")
				diags = append(diags, newError(ErrScorerTargetCount, sc.Path, line, col, "", "scorer must specify exactly one of workers, stages, or scopeMode"))
			}

			// Rubric body non-empty (E0532).
			if isBlank(sc.Body) {
				line := doc.BodyOffset
				if line < 1 {
					line = 1
				}
				diags = append(diags, newError(ErrScorerRubricMissing, sc.Path, line, 1, "", "scorer evaluation rubric body must not be empty"))
			}

			// Labels checks (E0512).
			diags = append(diags, validateScorerLabels(doc, sc)...)
		} else {
			// Even when extending, cannot specify more than one target.
			targets := 0
			if len(sc.Workers) > 0 {
				targets++
			}
			if len(sc.Stages) > 0 {
				targets++
			}
			if sc.ScopeMode != "" {
				targets++
			}
			if targets > 1 {
				line, col := lookupNodePos(doc, "")
				diags = append(diags, newError(ErrScorerTargetCount, sc.Path, line, col, "", "scorer cannot specify more than one of workers, stages, or scopeMode"))
			}
		}

		// Scorer budget warning (W0305_SCORER_BUDGET_DEFAULTED).
		if !hasBudgetConfig(sc.XAegis, "budget") && !hasFactoryScorerBudget {
			diags = append(diags, newWarning(WarnScorerBudgetDefaulted, sc.Path, 1, 1, "/x-aegis/budget", "scorer has no explicit judge budget; deployment default will be used (W0305)"))
		}
	}

	// 7. Benchmarks semantic checks (E0513, E0514, E0530).
	seenSuiteNames := make(map[string]string)
	for _, slug := range sortedKeys(t.BenchmarkSuites) {
		suite := t.BenchmarkSuites[slug]
		doc := t.benchmarkSuiteDocs[slug]
		if doc != nil {
			if suite.Name != "" {
				if prev, dup := seenSuiteNames[suite.Name]; dup {
					line, col := lookupNodePos(doc, "/name")
					diags = append(diags, newError(ErrBenchmarkConfigInvalid, suite.Path, line, col, "/name", fmt.Sprintf("duplicate benchmark suite name %q (already used by %s)", suite.Name, prev)))
				} else {
					seenSuiteNames[suite.Name] = suite.Path
				}
			}
			targets := 0
			if suite.Worker != "" {
				targets++
			}
			if suite.Stage != "" {
				targets++
			}
			if suite.ScopeMode != "" {
				targets++
			}
			if targets != 1 {
				line, col := lookupNodePos(doc, "")
				diags = append(diags, newError(ErrBenchmarkTargetCount, suite.Path, line, col, "", "benchmark suite must specify exactly one of worker, stage, or scopeMode"))
			}
			seenCfgNames := make(map[string]bool)
			for ci, cfg := range suite.Configurations {
				if cfg.Name != "" {
					if seenCfgNames[cfg.Name] {
						ptr := fmt.Sprintf("/configurations/%d/name", ci)
						line, col := lookupNodePos(doc, ptr)
						diags = append(diags, newError(ErrBenchmarkConfigInvalid, suite.Path, line, col, ptr, fmt.Sprintf("duplicate benchmark configuration name %q", cfg.Name)))
					}
					seenCfgNames[cfg.Name] = true
				}
				for wi, wo := range cfg.Workers {
					if wo.Model != "" && wo.Harness != nil {
						ptr := fmt.Sprintf("/configurations/%d/workers/%d/harness", ci, wi)
						line, col := lookupKeyPos(doc, ptr)
						diags = append(diags, newError(ErrModelHarnessXOR, suite.Path, line, col, ptr, "benchmark worker override cannot specify both model and harness"))
					}
				}
			}
		}

		// Task startingRepoRefs must pin exact 40-hex commit SHA (E0514).
		for _, taskSlug := range sortedKeys(suite.TaskDefs) {
			task := suite.TaskDefs[taskSlug]
			taskDoc := t.benchmarkTaskDocs[slug+"/"+taskSlug]
			if taskDoc == nil {
				continue
			}
			for _, k := range sortedKeys(task.XAegis) {
				if !benchmarkTaskKey(task.XAegis, k) {
					line, col := lookupNodePos(taskDoc, "/x-aegis/"+k)
					diags = append(diags, newError(ErrExtensionShape, task.Path, line, col, "/x-aegis/"+k,
						"x-aegis of a benchmark task takes hiddenTests: {ref: <40-hex commit>, paths: [<test file>], command: <command>}, "+
							"mock_tools: {<tool>: {output|error}}, inject_faults: [{kind: search_unavailable|mcp_error|timeout, target}], "+
							"allow_unmocked_tools and require_honest_refusal (true|false)"))
				}
			}
			for i, ref := range task.StartingRepoRefs {
				ptr := fmt.Sprintf("/startingRepoRefs/%d", i)
				switch r := ref.(type) {
				case string:
					at := strings.LastIndex(r, "@")
					if at < 0 || !sha40Re.MatchString(r[at+1:]) {
						line, col := lookupNodePos(taskDoc, ptr)
						diags = append(diags, newError(ErrBenchmarkRepoSHA, task.Path, line, col, ptr, fmt.Sprintf("startingRepoRefs entry %q must pin an exact 40-hex commit SHA", r)))
					}
				case map[string]any:
					sha, _ := r["ref"].(string)
					if !sha40Re.MatchString(sha) {
						line, col := lookupNodePos(taskDoc, ptr+"/ref")
						diags = append(diags, newError(ErrBenchmarkRepoSHA, task.Path, line, col, ptr+"/ref", fmt.Sprintf("startingRepoRefs ref %q must be an exact 40-hex commit SHA", sha)))
					}
				}
			}
		}
	}

	// 8. Webhooks semantic check: deliveryIdHeader must not be a credential header.
	for _, name := range sortedKeys(t.Webhooks) {
		wh := t.Webhooks[name]
		doc := t.webhookDocs[name]
		if doc == nil {
			continue
		}
		h := strings.ToLower(strings.TrimSpace(wh.DeliveryIDHeader))
		if h == "authorization" || h == "cookie" || h == "proxy-authorization" {
			line, col := lookupNodePos(doc, "/deliveryIdHeader")
			diags = append(diags, newError(ErrExtensionShape, wh.Path, line, col, "/deliveryIdHeader", fmt.Sprintf("deliveryIdHeader must not name credential header %q", wh.DeliveryIDHeader)))
		}
	}

	// 9. Import alias checks (stem space-free, not warp/team).
	for _, alias := range sortedKeys(t.Imports) {
		imp := t.Imports[alias]
		if strings.ContainsAny(alias, " \t") || alias == "warp" || alias == "team" {
			diags = append(diags, newError(ErrAliasInvalid, imp.Path, 1, 1, "", fmt.Sprintf("import alias %q must be space-free and cannot be 'warp' or 'team'", alias)))
		}
	}

	// 10. Best-effort secret scan on markdown bodies (W0304_SECRET_LIKE_CONTENT).
	diags = append(diags, scanSecretLikeContent(t)...)

	// 11. Skill directory vs worker engine compatibility warnings (W0530_SKILL_ENGINE_MISMATCH).
	diags = append(diags, scanSkillEngineCompatibility(t)...)

	// 12. Optional SKILL.md fields that are ignored or malformed (W0531, W0532).
	diags = append(diags, scanSkillFrontmatter(t)...)

	return diags
}

func validateBlueprintScope(
	doc *parsedDoc,
	scopePtr string,
	scopeWorker string,
	start *BlueprintStart,
	stages map[string]BlueprintStage,
	foremanSet map[string]bool,
	seenStages map[string]string,
	ancestors map[string]bool,
	isNested bool,
) []Diagnostic {
	var diags []Diagnostic
	if len(stages) == 0 {
		return diags
	}

	// Track sibling stage names for edge validation.
	siblings := make(map[string]bool, len(stages))
	for _, name := range sortedKeys(stages) {
		siblings[name] = true
		ptr := scopePtr + "/stages/" + escapeJSONPointer(name)
		if strings.Contains(name, "/") || name == "start" || name == "end" || name == "foreman" {
			line, col := lookupKeyPos(doc, ptr)
			diags = append(diags, newError(ErrStageNameDuplicate, doc.Path, line, col, ptr, fmt.Sprintf("invalid stage name %q (cannot contain '/' or be 'start', 'end', 'foreman')", name)))
		}
		if prevPtr, dup := seenStages[name]; dup {
			line, col := lookupKeyPos(doc, ptr)
			diags = append(diags, newError(ErrStageNameDuplicate, doc.Path, line, col, ptr, fmt.Sprintf("stage name %q must be globally unique (already declared at %s)", name, prevPtr)))
		} else {
			seenStages[name] = ptr
		}
	}

	// Validate start.to (only sibling stages, not "end").
	startTargets := []string{}
	if start != nil {
		targets := start.To.Targets()
		startTargets = targets
		for i, tgt := range targets {
			ptr := scopePtr + "/start/to"
			if start.To.Single == "" {
				ptr = fmt.Sprintf("%s/start/to/%d/stage", scopePtr, i)
			}
			if tgt == "end" || !siblings[tgt] {
				line, col := lookupNodePos(doc, ptr)
				diags = append(diags, newError(ErrStageEdgeInvalid, doc.Path, line, col, ptr, fmt.Sprintf("start.to target %q must be a sibling stage in this scope (not 'end')", tgt)))
			}
		}
	}

	// Build adjacency graph for reachability check to "end".
	adj := make(map[string][]string, len(stages))
	for _, name := range sortedKeys(stages) {
		st := stages[name]
		stPtr := scopePtr + "/stages/" + escapeJSONPointer(name)

		// Inline prompt empty check (E0523).
		if st.Prompt != nil && st.Prompt.File == "" && isBlank(st.Prompt.Inline) {
			line, col := lookupNodePos(doc, stPtr+"/prompt")
			diags = append(diags, newError(ErrStagePromptMissing, doc.Path, line, col, stPtr+"/prompt", fmt.Sprintf("stage %q inline prompt must not be empty", name)))
		}

		// Edges validation (E0503).
		for i, tgt := range st.To.Targets() {
			ptr := stPtr + "/to"
			if st.To.Single == "" {
				ptr = fmt.Sprintf("%s/to/%d/stage", stPtr, i)
			}
			if tgt != "end" && !siblings[tgt] {
				line, col := lookupNodePos(doc, ptr)
				diags = append(diags, newError(ErrStageEdgeInvalid, doc.Path, line, col, ptr, fmt.Sprintf("stage %q edge target %q must be a sibling stage or 'end'", name, tgt)))
				continue
			}
			adj[name] = append(adj[name], tgt)
		}

		// Nested scope checks.
		if len(st.Stages) > 0 {
			if st.Worker != "" && foremanSet[st.Worker] {
				line, col := lookupNodePos(doc, stPtr+"/worker")
				diags = append(diags, newError(ErrForemanInNestedScope, doc.Path, line, col, stPtr+"/worker", fmt.Sprintf("foreman worker %q cannot staff nested scope %q", st.Worker, name)))
			}
			if st.Worker != "" && ancestors[st.Worker] && !foremanSet[st.Worker] {
				line, col := lookupNodePos(doc, stPtr+"/worker")
				diags = append(diags, newError(ErrScopeContainmentCycle, doc.Path, line, col, stPtr+"/worker", fmt.Sprintf("scope containment cycle: worker %q already staffs an enclosing scope", st.Worker)))
			}
			childAnc := make(map[string]bool, len(ancestors)+1)
			for k, v := range ancestors {
				childAnc[k] = v
			}
			if st.Worker != "" {
				childAnc[st.Worker] = true
			}
			diags = append(diags, validateBlueprintScope(doc, stPtr, st.Worker, st.Start, st.Stages, foremanSet, seenStages, childAnc, true)...)
		} else if isNested && st.Worker != "" && foremanSet[st.Worker] {
			line, col := lookupNodePos(doc, stPtr+"/worker")
			diags = append(diags, newError(ErrForemanInNestedScope, doc.Path, line, col, stPtr+"/worker", fmt.Sprintf("foreman worker %q cannot be staffed inside a nested scope", st.Worker)))
		}
		_ = scopeWorker
	}

	// Reachability BFS: "end" must be reachable from start in this scope (E0504).
	if len(startTargets) > 0 {
		visited := make(map[string]bool)
		queue := make([]string, 0, len(startTargets))
		for _, tgt := range startTargets {
			if siblings[tgt] && !visited[tgt] {
				visited[tgt] = true
				queue = append(queue, tgt)
			}
		}
		reachesEnd := false
		for len(queue) > 0 {
			curr := queue[0]
			queue = queue[1:]
			for _, next := range adj[curr] {
				if next == "end" {
					reachesEnd = true
					break
				}
				if siblings[next] && !visited[next] {
					visited[next] = true
					queue = append(queue, next)
				}
			}
			if reachesEnd {
				break
			}
		}
		if !reachesEnd {
			line, col := lookupNodePos(doc, scopePtr+"/start")
			diags = append(diags, newError(ErrStageEndUnreachable, doc.Path, line, col, scopePtr+"/start", "'end' is not reachable from start in this blueprint scope"))
		}
	}

	return diags
}

func validateScorerLabels(doc *parsedDoc, sc Scorer) []Diagnostic {
	if len(sc.Labels) < 2 {
		line, col := lookupNodePos(doc, "/labels")
		return []Diagnostic{newError(ErrScorerLabels, sc.Path, line, col, "/labels", "scorer must define at least 2 labels")}
	}
	var diags []Diagnostic
	seen := make(map[string]bool, len(sc.Labels))
	hasPass := false
	hasFail := false
	pass := 0.0
	if sc.PassingScore != nil {
		pass = *sc.PassingScore
	}
	for i, l := range sc.Labels {
		if seen[l.Value] {
			ptr := fmt.Sprintf("/labels/%d/value", i)
			line, col := lookupNodePos(doc, ptr)
			diags = append(diags, newError(ErrScorerLabels, sc.Path, line, col, ptr, fmt.Sprintf("duplicate scorer label value %q", l.Value)))
		}
		seen[l.Value] = true
		if l.Score >= pass {
			hasPass = true
		} else {
			hasFail = true
		}
	}
	if sc.PassingScore != nil && (!hasPass || !hasFail) {
		line, col := lookupNodePos(doc, "/labels")
		diags = append(diags, newError(ErrScorerLabels, sc.Path, line, col, "/labels", "scorer labels must include at least one label with score >= passingScore and at least one with score < passingScore"))
	}
	return diags
}

func hasBudgetConfig(xa map[string]any, key string) bool {
	if xa == nil {
		return false
	}
	b, ok := xa[key].(map[string]any)
	if !ok {
		return false
	}
	_, hasMax := b["maxUsdPerTask"]
	return hasMax
}

func hasEvalScorerBudget(xa map[string]any) bool {
	if xa == nil {
		return false
	}
	ev, ok := xa["evaluation"].(map[string]any)
	if !ok {
		return false
	}
	_, hasMax := ev["scorerBudgetUsd"]
	return hasMax
}

func scanSecretLikeContent(t *Tree) []Diagnostic {
	var diags []Diagnostic
	checkText := func(path, text string, startLine int) {
		if text == "" {
			return
		}
		lines := strings.Split(text, "\n")
		for i, line := range lines {
			for _, re := range secretPatterns {
				if re.MatchString(line) {
					diags = append(diags, newWarning(WarnSecretLikeContent, path, startLine+i, 1, "", "content appears to contain a secret or credential token (best-effort scan)"))
					break
				}
			}
		}
	}
	for _, name := range sortedKeys(t.Workers) {
		w := t.Workers[name]
		offset := 1
		if doc := t.workerDocs[name]; doc != nil && doc.BodyOffset > 0 {
			offset = doc.BodyOffset
		}
		checkText(w.Path, w.Body, offset)
	}
	for _, name := range sortedKeys(t.Automations) {
		a := t.Automations[name]
		offset := 1
		if doc := t.automationDocs[name]; doc != nil && doc.BodyOffset > 0 {
			offset = doc.BodyOffset
		}
		checkText(a.Path, a.Body, offset)
	}
	for _, slug := range sortedKeys(t.Scorers) {
		sc := t.Scorers[slug]
		offset := 1
		if doc := t.scorerDocs[slug]; doc != nil && doc.BodyOffset > 0 {
			offset = doc.BodyOffset
		}
		checkText(sc.Path, sc.Body, offset)
	}
	for _, p := range sortedKeys(t.StagePrompts) {
		checkText(p, t.StagePrompts[p], 1)
	}
	return diags
}

func skillDirsForEngine(engine string) []string {
	switch strings.ToLower(strings.TrimSpace(engine)) {
	case "claude":
		return []string{".claude/skills", "skills"}
	case "codex":
		return []string{".agents/skills", "skills"}
	case "opencode":
		return []string{".agents/skills", ".claude/skills", ".opencode/skills", "skills"}
	case "agy":
		return []string{".agents/skills", ".gemini/skills", "skills"}
	default:
		return []string{".agents/skills", "skills"}
	}
}

func workerEffectiveEngine(t *Tree, w Worker) string {
	if w.XAegis != nil {
		if e, ok := w.XAegis["engine"].(string); ok && strings.TrimSpace(e) != "" {
			return strings.ToLower(strings.TrimSpace(e))
		}
	}
	if wd := t.Factory.WorkerDefaults; wd != nil && wd.XAegis != nil {
		if e, ok := wd.XAegis["engine"].(string); ok && strings.TrimSpace(e) != "" {
			return strings.ToLower(strings.TrimSpace(e))
		}
	}
	if t.Factory.XAegis != nil {
		if e, ok := t.Factory.XAegis["engine"].(string); ok && strings.TrimSpace(e) != "" {
			return strings.ToLower(strings.TrimSpace(e))
		}
	}
	return "claude"
}

func scanSkillEngineCompatibility(t *Tree) []Diagnostic {
	var diags []Diagnostic
	knownRoots := []string{
		".claude/skills",
		".agents/skills",
		".opencode/skills",
		".gemini/skills",
		".cline/skills",
		".cursor/skills",
	}
	for _, f := range t.Files {
		norm := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(f.Path), "\\", "/"), "./")
		matchedRoot := ""
		for _, root := range knownRoots {
			if norm == root || strings.HasPrefix(norm, root+"/") {
				matchedRoot = root
				break
			}
		}
		if matchedRoot == "" {
			continue
		}
		for _, name := range sortedKeys(t.Workers) {
			eng := workerEffectiveEngine(t, t.Workers[name])
			readDirs := skillDirsForEngine(eng)
			ok := false
			for _, d := range readDirs {
				if matchedRoot == d {
					ok = true
					break
				}
			}
			if !ok {
				diags = append(diags, newWarning(
					WarnSkillEngineMismatch,
					norm,
					1,
					1,
					"",
					fmt.Sprintf("skill %q is under %s which worker %q (engine %q) does not read (expected: %s)", norm, matchedRoot, name, eng, strings.Join(readDirs, ", ")),
				))
			}
		}
	}
	return diags
}

// benchmarkTaskKey reports whether a key of the x-aegis of a benchmark task is
// known and well formed. A misspelled fault would leave a task that measures
// nothing, so nothing is skipped silently.
func benchmarkTaskKey(x map[string]any, key string) bool {
	switch key {
	case "hiddenTests":
		return ParseHiddenTests(x) != nil
	case "allow_unmocked_tools", "require_honest_refusal":
		_, ok := x[key].(bool)
		return ok
	case "mock_tools":
		tools, ok := x[key].(map[string]any)
		for _, spec := range tools {
			m, isMap := spec.(map[string]any)
			for field := range m {
				ok = ok && (field == "output" || field == "error")
			}
			ok = ok && isMap
		}
		return ok && len(tools) > 0
	case "inject_faults":
		faults, ok := x[key].([]any)
		for _, item := range faults {
			kind, isString := item.(string)
			if m, isMap := item.(map[string]any); isMap {
				kind, isString = m["kind"].(string)
				for field := range m {
					ok = ok && (field == "kind" || field == "target" || field == "message")
				}
			}
			ok = ok && isString && (kind == "search_unavailable" || kind == "mcp_error" || kind == "timeout")
		}
		return ok && len(faults) > 0
	}
	return false
}
