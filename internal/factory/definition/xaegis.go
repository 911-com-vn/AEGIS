package definition

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
)

// x-aegis registry (single source of truth for F15 §6 and cross-phase keys).
var (
	aliasRe        = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,47}$`)
	runnerLabelRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,63}$`)
	taskClassRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	templateDbRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_$]{0,62}$`)
	allowedEngines = map[string]bool{
		"claude":   true,
		"codex":    true,
		"agy":      true,
		"qodercli": true,
		"acp":      true,
		"deepseek": true,
		"mock":     true,
	}
	allowedProfiles = map[string]bool{
		"readonly": true,
	}
	allowedComplexity = map[string]bool{
		"easy":   true,
		"medium": true,
		"hard":   true,
	}
	allowedReasoning = map[string]bool{
		"low":    true,
		"medium": true,
		"high":   true,
	}
	allowedIsolation = map[string]bool{
		"container": true,
		"gvisor":    true,
		"microvm":   true,
	}
	allowedContextMode = map[string]bool{
		"full":         true,
		"blind_review": true,
	}
	allowedTicketMode = map[string]bool{
		"freeform": true,
		"strict":   true,
	}
	allowedTicketOnMissing = map[string]bool{
		"reject":     true,
		"park_human": true,
	}
	hhmmRe = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
	allowedSelfImpMode = map[string]bool{
		"definition_pr":    true,
		"console_proposal": true,
	}
	allowedReviewerType = map[string]bool{
		"admins": true,
		"team":   true,
		"custom": true,
		"none":   true,
	}
	allowedFactoryXAegisKeys = map[string]bool{
		"workspaceId":     true,
		"alias":           true,
		"budget":          true,
		"scorerBudget":    true,
		"selfImprovement": true,
		"engine":          true,
		"profile":         true,
		"taskClass":       true,
		"complexity":      true,
		"reasoningLevel":  true,
		"judgeDefaults":   true,
		"evaluation":      true,
		"metrics":         true,
		"isolation":       true,
		"egressBroker":    true,
		"ticketContract":  true,
		"shiftWindow":     true,
		"publish":         true,
		"sources":         true,
	}
	allowedWorkerDefaultsXAegisKeys = map[string]bool{
		"budget":         true,
		"engine":         true,
		"profile":        true,
		"model":          true,
		"taskClass":      true,
		"complexity":     true,
		"reasoningLevel": true,
		"isolation":      true,
		"egressBroker":   true,
	}
	allowedWorkerXAegisKeys = map[string]bool{
		"budget":         true,
		"engine":         true,
		"profile":        true,
		"model":          true,
		"runnerLabels":   true,
		"taskClass":      true,
		"complexity":     true,
		"reasoningLevel": true,
		"isolation":      true,
		"egressBroker":   true,
		"contextMode":    true,
	}
	allowedScorerXAegisKeys = map[string]bool{
		"budget":          true,
		"engine":          true,
		"profile":         true,
		"model":           true,
		"reasoningLevel":  true,
		"judge":           true,
		"selfImprovement": true,
		"evaluator":       true,
	}
	allowedAutomationXAegisKeys = map[string]bool{
		"budget": true,
	}
	allowedStageXAegisKeys = map[string]bool{
		"taskClass":            true,
		"complexity":           true,
		"maxEntries":           true,
		"verifyCommands":       true,
		"verifyTimeoutSec":     true,
		"proveRedGreen":        true,
		"proveTestCommand":     true,
		"riskSort":             true,
		"riskShadowMode":       true,
		"maxAddedLines":        true,
		"forbiddenPaths":       true,
		"contextMode":          true,
		"bestOf":               true,
		"bestOfWhenComplexity": true,
	}
	allowedEdgeXAegisKeys = map[string]bool{
		"if": true,
	}
	allowedGateXAegisKeys = map[string]bool{
		"onApprove":          true,
		"onChangesRequested": true,
	}
	allowedBenchConfigXAegisKeys = map[string]bool{
		"runner": true,
		"branch": true,
	}
	allowedSelfImpAgentXAegisKeys = map[string]bool{
		"engine":       true,
		"model":        true,
		"profile":      true,
		"budget":       true,
		"runnerLabels": true,
	}
	allowedRouterXAegisKeys = map[string]bool{
		"name":           true,
		"type":           true,
		"default":        true,
		"routing":        true,
		"engine":         true,
		"rules":          true,
		"reasoningLevel": true,
	}
	allowedBudgetKeys = map[string]bool{
		"maxUsdPerTask":  true,
		"maxRunsPerTask": true,
		"maxDepth":       true,
	}
	allowedSelfImpKeys = map[string]bool{
		"mode":               true,
		"failedRunThreshold": true,
		"reviewerType":       true,
		"reviewerEmails":     true,
		"budgetUSD":          true,
		"regressionGate":     true,
		"auto":               true,
	}
	allowedJudgeDefaultsKeys = map[string]bool{
		"provider": true,
		"model":    true,
		"route":    true,
	}
	allowedEvaluationKeys = map[string]bool{
		"scorerBudgetUsd":    true,
		"benchmarkBudgetUsd": true,
		"maxParallel":        true,
		"practiceClone":      true,
	}
	allowedMetricsKeys = map[string]bool{
		"platformHourlyRateUSD": true,
		"agentLogins":           true,
	}
	allowedRouterRuleKeys = map[string]bool{
		"when":           true,
		"engine":         true,
		"model":          true,
		"reasoningLevel": true,
		"tier":           true,
	}
	allowedRouterWhenKeys = map[string]bool{
		"taskClass":  true,
		"stage":      true,
		"model":      true,
		"workerRole": true,
		"complexity": true,
	}
	allowedEgressBrokerKeys = map[string]bool{
		"enabled":              true,
		"injectCredentials":    true,
		"enforceNetworkPolicy": true,
	}
	allowedPracticeCloneKeys = map[string]bool{
		"enabled":    true,
		"templateDb": true,
	}
	allowedRegressionGateKeys = map[string]bool{
		"enabled":        true,
		"suiteSlug":      true,
		"maxCandidates":  true,
		"minScoreDelta":  true,
		"maxRegressions": true,
		"evalBudgetUSD":  true,
	}
)

func validateXAegis(t *Tree, opts Options) []Diagnostic {
	var diags []Diagnostic

	// 1. factory.yaml x-aegis
	if t.factoryDoc != nil {
		if m, ok := t.factoryDoc.Data.(map[string]any); ok {
			if raw, exists := m["x-aegis"]; exists {
				diags = append(diags, validateXAegisMap(t, t.factoryDoc, "/x-aegis", raw, allowedFactoryXAegisKeys, "factory", opts)...)
			}
			// workerDefaults / agentDefaults x-aegis
			for _, defKey := range []string{"workerDefaults", "agentDefaults"} {
				if wd, ok := m[defKey].(map[string]any); ok {
					if raw, exists := wd["x-aegis"]; exists {
						diags = append(diags, validateXAegisMap(t, t.factoryDoc, "/"+defKey+"/x-aegis", raw, allowedWorkerDefaultsXAegisKeys, "workerDefaults", opts)...)
					}
				}
			}
			// Blueprint stage & gate x-aegis
			if bp, ok := m["blueprint"].(map[string]any); ok {
				diags = append(diags, validateStartEdgesXAegis(t.factoryDoc, "/blueprint/start", bp["start"])...)
				if stages, ok := bp["stages"].(map[string]any); ok {
					diags = append(diags, validateBlueprintStagesXAegis(t, t.factoryDoc, "/blueprint/stages", stages, opts)...)
				}
			}
		}
	}

	// 2. Workers x-aegis + conflict check (L10: profile allowed alongside model/harness)
	for _, name := range sortedKeys(t.Workers) {
		doc := t.workerDocs[name]
		if doc == nil {
			continue
		}
		if m, ok := doc.Data.(map[string]any); ok {
			if raw, exists := m["x-aegis"]; exists {
				diags = append(diags, validateXAegisMap(t, doc, "/x-aegis", raw, allowedWorkerXAegisKeys, "worker", opts)...)
				if xa, ok := raw.(map[string]any); ok {
					diags = append(diags, checkXAegisHarnessConflict(doc, m, xa)...)
				}
			}
		}
	}

	// 3. Scorers x-aegis + conflict check
	for _, slug := range sortedKeys(t.Scorers) {
		doc := t.scorerDocs[slug]
		if doc == nil {
			continue
		}
		if m, ok := doc.Data.(map[string]any); ok {
			if raw, exists := m["x-aegis"]; exists {
				diags = append(diags, validateXAegisMap(t, doc, "/x-aegis", raw, allowedScorerXAegisKeys, "scorer", opts)...)
				if xa, ok := raw.(map[string]any); ok {
					diags = append(diags, checkXAegisHarnessConflict(doc, m, xa)...)
				}
			}
		}
	}

	// 4. Automations x-aegis (L9 allows x-aegis.budget)
	for _, name := range sortedKeys(t.Automations) {
		doc := t.automationDocs[name]
		if doc == nil {
			continue
		}
		if m, ok := doc.Data.(map[string]any); ok {
			if raw, exists := m["x-aegis"]; exists {
				diags = append(diags, validateXAegisMap(t, doc, "/x-aegis", raw, allowedAutomationXAegisKeys, "automation", opts)...)
			}
		}
	}

	// 5. Benchmark configurations x-aegis
	for _, slug := range sortedKeys(t.BenchmarkSuites) {
		doc := t.benchmarkSuiteDocs[slug]
		if doc == nil {
			continue
		}
		if m, ok := doc.Data.(map[string]any); ok {
			if cfgs, ok := m["configurations"].([]any); ok {
				for i, cfg := range cfgs {
					cfgMap, ok := cfg.(map[string]any)
					if !ok {
						continue
					}
					cfgPtr := fmt.Sprintf("/configurations/%d", i)
					if raw, exists := cfgMap["x-aegis"]; exists {
						diags = append(diags, validateXAegisMap(t, doc, cfgPtr+"/x-aegis", raw, allowedBenchConfigXAegisKeys, "benchConfig", opts)...)
					}
					if workers, ok := cfgMap["workers"].([]any); ok {
						for j, w := range workers {
							wm, ok := w.(map[string]any)
							if !ok {
								continue
							}
							wPtr := fmt.Sprintf("%s/workers/%d", cfgPtr, j)
							if raw, exists := wm["x-aegis"]; exists {
								diags = append(diags, validateXAegisMap(t, doc, wPtr+"/x-aegis", raw, allowedBenchConfigXAegisKeys, "benchConfig", opts)...)
								if xa, ok := raw.(map[string]any); ok {
									if _, hasBranch := xa["branch"]; hasBranch {
										if _, hasModel := wm["model"]; hasModel {
											line, col := lookupNodePos(doc, wPtr+"/x-aegis/branch")
											diags = append(diags, newError(ErrBenchmarkBranchOverride, doc.Path, line, col, wPtr+"/x-aegis/branch", "x-aegis.branch cannot be combined with model override"))
										}
										if _, hasHarness := wm["harness"]; hasHarness {
											line, col := lookupNodePos(doc, wPtr+"/x-aegis/branch")
											diags = append(diags, newError(ErrBenchmarkBranchOverride, doc.Path, line, col, wPtr+"/x-aegis/branch", "x-aegis.branch cannot be combined with harness override"))
										}
									}
								}
							}
						}
					}
				}
			}
		}
	}

	// 6. Router files (AEGIS extension)
	for _, slug := range sortedKeys(t.Routers) {
		doc := t.routerDocs[slug]
		if doc == nil {
			continue
		}
		diags = append(diags, validateRouterDoc(doc)...)
	}

	// 7. self-improvement/agent.md (AEGIS extension)
	if t.selfImpDoc != nil && t.selfImpDoc.HasFM {
		if m, ok := t.selfImpDoc.Data.(map[string]any); ok {
			for k := range m {
				if k != "x-aegis" {
					ptr := "/" + escapeJSONPointer(k)
					line, col := lookupKeyPos(t.selfImpDoc, ptr)
					diags = append(diags, newError(ErrExtensionShape, t.selfImpDoc.Path, line, col, ptr, fmt.Sprintf("self-improvement/agent.md frontmatter may only contain x-aegis, got %q", k)))
				}
			}
			if raw, exists := m["x-aegis"]; exists {
				diags = append(diags, validateXAegisMap(t, t.selfImpDoc, "/x-aegis", raw, allowedSelfImpAgentXAegisKeys, "selfImpAgent", opts)...)
			}
		}
	}

	return diags
}

func validateBlueprintStagesXAegis(tree *Tree, doc *parsedDoc, basePtr string, stages map[string]any, opts Options) []Diagnostic {
	var diags []Diagnostic
	for _, name := range sortedKeys(stages) {
		st, ok := stages[name].(map[string]any)
		if !ok {
			continue
		}
		stPtr := basePtr + "/" + escapeJSONPointer(name)
		if raw, exists := st["x-aegis"]; exists {
			diags = append(diags, validateXAegisMap(tree, doc, stPtr+"/x-aegis", raw, allowedStageXAegisKeys, "stage", opts)...)
			if xa, ok := raw.(map[string]any); ok {
				if cm, _ := xa["contextMode"].(string); cm == "blind_review" && tree != nil {
					workerName, _ := st["worker"].(string)
					if workerName == "" && tree.Factory.Blueprint != nil {
						workerName = tree.Factory.Blueprint.Worker
					}
					if w, ok := tree.Workers[workerName]; ok {
						prof, _ := w.XAegis["profile"].(string)
						if prof != "readonly" {
							line, col := lookupNodePos(doc, stPtr+"/x-aegis/contextMode")
							diags = append(diags, newWarning(WarnBlindReviewNotReadonly, doc.Path, line, col, stPtr+"/x-aegis/contextMode",
								fmt.Sprintf("stage %q uses blind_review without x-aegis.profile: readonly on worker %q", name, workerName)))
						}
					}
				}
			}
		}
		diags = append(diags, validateStartEdgesXAegis(doc, stPtr+"/start", st["start"])...)
		if edges, ok := st["to"].([]any); ok {
			for i, raw := range edges {
				edge, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				if x, exists := edge["x-aegis"]; exists {
					ePtr := fmt.Sprintf("%s/to/%d/x-aegis", stPtr, i)
					diags = append(diags, validateXAegisMap(tree, doc, ePtr, x, allowedEdgeXAegisKeys, "edge", opts)...)
				}
			}
		}
		if gates, ok := st["gates"].(map[string]any); ok {
			for _, gName := range sortedKeys(gates) {
				g, ok := gates[gName].(map[string]any)
				if !ok {
					continue
				}
				gPtr := stPtr + "/gates/" + escapeJSONPointer(gName)
				if raw, exists := g["x-aegis"]; exists {
					diags = append(diags, validateXAegisMap(tree, doc, gPtr+"/x-aegis", raw, allowedGateXAegisKeys, "gate", opts)...)
				}
			}
		}
		if sub, ok := st["stages"].(map[string]any); ok {
			diags = append(diags, validateBlueprintStagesXAegis(tree, doc, stPtr+"/stages", sub, opts)...)
		}
	}
	return diags
}

// validateStartEdgesXAegis rejects conditions on start edges: no stage has run
// yet, so there are no outputs to read.
func validateStartEdgesXAegis(doc *parsedDoc, ptr string, start any) []Diagnostic {
	m, _ := start.(map[string]any)
	edges, _ := m["to"].([]any)
	var diags []Diagnostic
	for i, raw := range edges {
		edge, _ := raw.(map[string]any)
		if _, exists := edge["x-aegis"]; !exists {
			continue
		}
		ePtr := fmt.Sprintf("%s/to/%d/x-aegis", ptr, i)
		line, col := lookupNodePos(doc, ePtr)
		diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, ePtr, "a start edge cannot carry x-aegis: there are no stage outputs to test yet"))
	}
	return diags
}

// checkEdgeCondition returns why an edge's x-aegis.if is malformed, or "".
func checkEdgeCondition(v any) string {
	const shape = "x-aegis.if must be {output: <name>} with exactly one of equals, gte, lte"
	m, ok := v.(map[string]any)
	if !ok || len(m) != 2 {
		return shape
	}
	if name, ok := m["output"].(string); !ok || name == "" {
		return shape
	}
	if want, ok := m["equals"]; ok {
		switch want.(type) {
		case string, bool:
			return ""
		}
		if _, ok := toFloat64(want); ok {
			return ""
		}
		return "x-aegis.if.equals must be a string, a number or a boolean"
	}
	for _, op := range []string{"gte", "lte"} {
		if bound, ok := m[op]; ok {
			if _, ok := toFloat64(bound); !ok {
				return "x-aegis.if." + op + " must be a number"
			}
			return ""
		}
	}
	return shape
}

func checkXAegisHarnessConflict(doc *parsedDoc, obj, xa map[string]any) []Diagnostic {
	var diags []Diagnostic
	_, hasCoreModel := obj["model"]
	_, hasCoreHarness := obj["harness"]
	if !hasCoreModel && !hasCoreHarness {
		return nil
	}
	// Anchor L10: x-aegis.profile IS allowed alongside core model/harness.
	// Only x-aegis.engine and x-aegis.model conflict with core model/harness.
	for _, key := range []string{"engine", "model"} {
		if _, exists := xa[key]; exists {
			ptr := "/x-aegis/" + key
			line, col := lookupKeyPos(doc, ptr)
			diags = append(diags, newError(ErrHarnessConflict, doc.Path, line, col, ptr, fmt.Sprintf("x-aegis.%s cannot be used alongside core model or harness", key)))
		}
	}
	return diags
}

func validateXAegisMap(tree *Tree, doc *parsedDoc, ptr string, raw any, allowed map[string]bool, scope string, opts Options) []Diagnostic {
	m, ok := raw.(map[string]any)
	if !ok {
		line, col := lookupNodePos(doc, ptr)
		return []Diagnostic{newError(ErrExtensionShape, doc.Path, line, col, ptr, "x-aegis must be an object")}
	}
	var diags []Diagnostic
	for _, k := range sortedKeys(m) {
		kPtr := ptr + "/" + escapeJSONPointer(k)
		if !allowed[k] {
			line, col := lookupKeyPos(doc, kPtr)
			diags = append(diags, newError(ErrXAegisUnknownKey, doc.Path, line, col, kPtr, fmt.Sprintf("unknown x-aegis key %q for %s", k, scope)))
			continue
		}
		val := m[k]
		switch k {
		case "if":
			if msg := checkEdgeCondition(val); msg != "" {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, msg))
			}
		case "maxEntries":
			if n, ok := toInt64(val); !ok || n < 1 || n > 10 {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "x-aegis.maxEntries must be an integer from 1 to 10"))
			}
		case "verifyCommands":
			arr, ok := val.([]any)
			if !ok || len(arr) == 0 || len(arr) > 10 {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "x-aegis.verifyCommands must be an array of 1 to 10 non-empty strings"))
				continue
			}
			for i, item := range arr {
				s, ok := item.(string)
				if !ok || strings.TrimSpace(s) == "" || len(s) > 512 {
					itemPtr := fmt.Sprintf("%s/%d", kPtr, i)
					line, col := lookupNodePos(doc, itemPtr)
					diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, itemPtr, "x-aegis.verifyCommands entries must be non-empty strings of length <= 512"))
				}
			}
		case "verifyTimeoutSec":
			if n, ok := toInt64(val); !ok || n < 10 || n > 1800 {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "x-aegis.verifyTimeoutSec must be an integer from 10 to 1800"))
			}
		case "proveRedGreen", "riskSort", "riskShadowMode":
			if _, ok := val.(bool); !ok {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, fmt.Sprintf("x-aegis.%s must be true or false", k)))
			}
		case "proveTestCommand":
			if s, ok := val.(string); !ok || strings.TrimSpace(s) == "" || len(s) > 512 {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "x-aegis.proveTestCommand must be a non-empty string of length <= 512"))
			}
		case "maxAddedLines":
			if n, ok := toInt64(val); !ok || n < 1 || n > 100000 {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "x-aegis.maxAddedLines must be an integer from 1 to 100000"))
			}
		case "forbiddenPaths":
			arr, ok := val.([]any)
			if !ok || len(arr) == 0 || len(arr) > 32 {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "x-aegis.forbiddenPaths must be an array of 1 to 32 glob patterns"))
				continue
			}
			for i, item := range arr {
				s, ok := item.(string)
				t := strings.TrimSpace(s)
				norm := strings.ReplaceAll(t, "\\", "/")
				if !ok || t == "" || len(t) > 256 || strings.HasPrefix(norm, "/") || hasParentTraversal(norm) {
					itemPtr := fmt.Sprintf("%s/%d", kPtr, i)
					line, col := lookupNodePos(doc, itemPtr)
					diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, itemPtr, "x-aegis.forbiddenPaths entries must be relative glob patterns without '..' (len <= 256)"))
				}
			}
		case "contextMode":
			s, ok := val.(string)
			if !ok || !allowedContextMode[s] {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "x-aegis.contextMode must be 'full' or 'blind_review'"))
			}
		case "bestOf":
			if n, ok := toInt64(val); !ok || n < 1 || n > 3 {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "x-aegis.bestOf must be an integer from 1 to 3"))
			}
		case "bestOfWhenComplexity":
			s, ok := val.(string)
			if !ok || !allowedComplexity[s] {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "x-aegis.bestOfWhenComplexity must be one of easy, medium, hard"))
			}
		case "workspaceId":
			s, ok := val.(string)
			if !ok || len(s) < 1 || len(s) > 128 {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "x-aegis.workspaceId must be a string of length 1..128"))
			} else if opts.WorkspaceID != "" && s != opts.WorkspaceID {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrXAegisWorkspaceMismatch, doc.Path, line, col, kPtr, fmt.Sprintf("x-aegis.workspaceId %q does not match expected workspace %q", s, opts.WorkspaceID)))
			}
		case "alias":
			s, ok := val.(string)
			if !ok || !aliasRe.MatchString(s) {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrAliasInvalid, doc.Path, line, col, kPtr, "x-aegis.alias must match ^[a-z0-9][a-z0-9_-]{1,47}$"))
			}
		case "budget":
			code := ErrBudgetBounds
			if scope == "scorer" {
				code = ErrScorerBudgetInvalid
			}
			diags = append(diags, validateBudget(doc, kPtr, val, code)...)
		case "scorerBudget":
			diags = append(diags, validateBudget(doc, kPtr, val, ErrScorerBudgetInvalid)...)
		case "selfImprovement":
			if scope == "scorer" {
				if _, ok := val.(bool); !ok {
					line, col := lookupNodePos(doc, kPtr)
					diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "scorer x-aegis.selfImprovement must be a boolean"))
				}
			} else {
				diags = append(diags, validateSelfImprovement(tree, doc, kPtr, val)...)
			}
		case "engine":
			s, ok := val.(string)
			if !ok || !allowedEngines[s] {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrEngineOrProfileUnknown, doc.Path, line, col, kPtr, fmt.Sprintf("unknown x-aegis.engine %v", val)))
			}
		case "profile":
			s, ok := val.(string)
			if !ok || !allowedProfiles[s] {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrEngineOrProfileUnknown, doc.Path, line, col, kPtr, fmt.Sprintf("unknown x-aegis.profile %v", val)))
			}
		case "model":
			s, ok := val.(string)
			if !ok || len(s) < 1 || len(s) > 128 {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "x-aegis.model must be a string of length 1..128"))
			}
		case "runnerLabels":
			arr, ok := val.([]any)
			if !ok || len(arr) > 8 {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "x-aegis.runnerLabels must be an array of at most 8 strings"))
				continue
			}
			for i, item := range arr {
				s, ok := item.(string)
				if !ok || !runnerLabelRe.MatchString(s) {
					itemPtr := fmt.Sprintf("%s/%d", kPtr, i)
					line, col := lookupNodePos(doc, itemPtr)
					diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, itemPtr, "runnerLabel must match ^[a-z0-9][a-z0-9_.-]{0,63}$"))
				}
			}
		case "taskClass":
			s, ok := val.(string)
			if !ok || !taskClassRe.MatchString(s) {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "x-aegis.taskClass must match ^[a-z0-9][a-z0-9_-]{0,31}$"))
			}
		case "complexity":
			s, ok := val.(string)
			if !ok || !allowedComplexity[s] {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "x-aegis.complexity must be one of easy, medium, hard"))
			}
		case "reasoningLevel":
			s, ok := val.(string)
			if !ok || !allowedReasoning[s] {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "x-aegis.reasoningLevel must be one of low, medium, high"))
			}
		case "isolation":
			s, ok := val.(string)
			if !ok || !allowedIsolation[s] {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "x-aegis.isolation must be one of container, gvisor, microvm"))
			}
		case "egressBroker":
			diags = append(diags, validateEgressBroker(doc, kPtr, val)...)
		case "evaluator":
			diags = append(diags, validateEvaluatorObject(doc, kPtr, val)...)
		case "judgeDefaults", "judge":
			diags = append(diags, validateJudgeObject(doc, kPtr, val, k == "judge")...)
		case "evaluation":
			diags = append(diags, validateEvaluationObject(doc, kPtr, val)...)
		case "metrics":
			diags = append(diags, validateMetricsObject(doc, kPtr, val)...)
		case "ticketContract":
			diags = append(diags, validateTicketContract(doc, kPtr, val)...)
		case "shiftWindow":
			diags = append(diags, validateShiftWindow(doc, kPtr, val)...)
		case "sources":
			m, ok := val.(map[string]any)
			for key, v := range m {
				_, isBool := v.(bool)
				label, isText := v.(string)
				ok = ok && ((key == "ciFailures" && isBool) || (key == "issueLabel" && isText && len(label) > 0 && len(label) <= 50))
			}
			if !ok {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "x-aegis.sources must be {ciFailures: true|false, issueLabel: <label>}"))
			}
		case "publish":
			m, _ := val.(map[string]any)
			bad := m["mode"] != "draft_pr"
			for key, v := range m {
				s, ok := v.(string)
				bad = bad || !ok || (key != "mode" && (key != "base" || !publishBaseRe.MatchString(s) || strings.Contains(s, "..")))
			}
			if bad {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "x-aegis.publish must be {mode: draft_pr, base: <branch>}"))
			}
		case "runner", "branch", "onApprove", "onChangesRequested":
			if s, ok := val.(string); !ok || strings.TrimSpace(s) == "" {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, fmt.Sprintf("x-aegis.%s must be a non-empty string", k)))
			}
		}
	}
	return diags
}

var publishBaseRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}$`)

func validateEgressBroker(doc *parsedDoc, ptr string, raw any) []Diagnostic {
	if raw == nil {
		return nil
	}
	if _, ok := raw.(bool); ok {
		return nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		line, col := lookupNodePos(doc, ptr)
		return []Diagnostic{newError(ErrExtensionShape, doc.Path, line, col, ptr, "x-aegis.egressBroker must be an object or boolean")}
	}
	var diags []Diagnostic
	for _, k := range sortedKeys(m) {
		kPtr := ptr + "/" + escapeJSONPointer(k)
		if !allowedEgressBrokerKeys[k] {
			line, col := lookupKeyPos(doc, kPtr)
			diags = append(diags, newError(ErrXAegisUnknownKey, doc.Path, line, col, kPtr, fmt.Sprintf("unknown egressBroker key %q", k)))
			continue
		}
		if v := m[k]; v != nil {
			if _, ok := v.(bool); !ok {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, fmt.Sprintf("x-aegis.egressBroker.%s must be a boolean", k)))
			}
		}
	}
	return diags
}

// validateEvaluatorObject mirrors the F18 B6 contract (eval/validate.go
// checkEvaluatorShape): x-aegis.evaluator is an object {mode, rules[]} where
// each rule is one of regex_match, required_artifact, exit_code, json_schema.
func validateEvaluatorObject(doc *parsedDoc, ptr string, raw any) []Diagnostic {
	m, ok := raw.(map[string]any)
	if !ok {
		line, col := lookupNodePos(doc, ptr)
		return []Diagnostic{newError(ErrExtensionShape, doc.Path, line, col, ptr, "x-aegis.evaluator must be an object {mode, rules[]}")}
	}
	var diags []Diagnostic
	mode, _ := m["mode"].(string)
	if mode != "llm" && mode != "deterministic" {
		line, col := lookupNodePos(doc, ptr+"/mode")
		diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, ptr+"/mode", "x-aegis.evaluator.mode must be 'llm' or 'deterministic'"))
	}
	rulesRaw, hasRules := m["rules"]
	if !hasRules {
		if mode == "deterministic" {
			line, col := lookupNodePos(doc, ptr+"/rules")
			diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, ptr+"/rules", "x-aegis.evaluator.rules is required when mode is 'deterministic'"))
		}
		return diags
	}
	arr, ok := rulesRaw.([]any)
	if !ok || len(arr) == 0 {
		line, col := lookupNodePos(doc, ptr+"/rules")
		diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, ptr+"/rules", "x-aegis.evaluator.rules must be a non-empty array"))
		return diags
	}
	for i, item := range arr {
		itemPtr := fmt.Sprintf("%s/rules/%d", ptr, i)
		rm, ok := item.(map[string]any)
		if !ok {
			line, col := lookupNodePos(doc, itemPtr)
			diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, itemPtr, fmt.Sprintf("evaluator.rules[%d] must be an object", i)))
			continue
		}
		typ, _ := rm["type"].(string)
		switch typ {
		case "regex_match":
			p, _ := rm["pattern"].(string)
			if p == "" {
				line, col := lookupNodePos(doc, itemPtr+"/pattern")
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, itemPtr+"/pattern", fmt.Sprintf("evaluator.rules[%d].pattern is required for regex_match", i)))
			} else if _, err := regexp.Compile(p); err != nil {
				line, col := lookupNodePos(doc, itemPtr+"/pattern")
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, itemPtr+"/pattern", fmt.Sprintf("evaluator.rules[%d].pattern is invalid regex: %v", i, err)))
			}
		case "required_artifact":
			if a, _ := rm["artifact"].(string); a == "" {
				line, col := lookupNodePos(doc, itemPtr+"/artifact")
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, itemPtr+"/artifact", fmt.Sprintf("evaluator.rules[%d].artifact is required", i)))
			}
		case "exit_code":
			v, exists := rm["exit_code"]
			if !exists {
				line, col := lookupNodePos(doc, itemPtr+"/exit_code")
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, itemPtr+"/exit_code", fmt.Sprintf("evaluator.rules[%d].exit_code is required", i)))
				continue
			}
			validInt := false
			switch n := v.(type) {
			case int, int64:
				validInt = true
			case float64:
				validInt = math.Trunc(n) == n && !math.IsNaN(n) && !math.IsInf(n, 0)
			}
			if !validInt {
				line, col := lookupNodePos(doc, itemPtr+"/exit_code")
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, itemPtr+"/exit_code", fmt.Sprintf("evaluator.rules[%d].exit_code must be an integer", i)))
			}
		case "json_schema":
			if s, _ := rm["schema"].(string); s == "" {
				line, col := lookupNodePos(doc, itemPtr+"/schema")
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, itemPtr+"/schema", fmt.Sprintf("evaluator.rules[%d].schema is required", i)))
			}
		case "diff_max_added":
			if n, ok := toInt64(rm["max_added_lines"]); !ok || n < 1 {
				line, col := lookupNodePos(doc, itemPtr+"/max_added_lines")
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, itemPtr+"/max_added_lines", fmt.Sprintf("evaluator.rules[%d].max_added_lines must be a positive integer", i)))
			}
		case "forbidden_paths_clean", "harness_passed":
			// No extra fields required; checks _verify.forbidden_ok == true.
		default:
			line, col := lookupNodePos(doc, itemPtr+"/type")
			diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, itemPtr+"/type", fmt.Sprintf("unknown evaluator rule type %q", typ)))
		}
	}
	return diags
}

func validatePracticeClone(doc *parsedDoc, ptr string, raw any) []Diagnostic {
	m, ok := raw.(map[string]any)
	if !ok {
		line, col := lookupNodePos(doc, ptr)
		return []Diagnostic{newError(ErrExtensionShape, doc.Path, line, col, ptr, "x-aegis.evaluation.practiceClone must be an object")}
	}
	var diags []Diagnostic
	for _, k := range sortedKeys(m) {
		kPtr := ptr + "/" + escapeJSONPointer(k)
		if !allowedPracticeCloneKeys[k] {
			line, col := lookupKeyPos(doc, kPtr)
			diags = append(diags, newError(ErrXAegisUnknownKey, doc.Path, line, col, kPtr, fmt.Sprintf("unknown practiceClone key %q", k)))
		}
	}
	enabled := false
	if v := m["enabled"]; v != nil {
		b, ok := v.(bool)
		if !ok {
			line, col := lookupNodePos(doc, ptr+"/enabled")
			diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, ptr+"/enabled", "x-aegis.evaluation.practiceClone.enabled must be a boolean"))
		} else {
			enabled = b
		}
	}
	if tpl, hasTpl := m["templateDb"]; hasTpl && tpl != nil {
		s, ok := tpl.(string)
		if !ok || !templateDbRe.MatchString(s) {
			line, col := lookupNodePos(doc, ptr+"/templateDb")
			diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, ptr+"/templateDb", "x-aegis.evaluation.practiceClone.templateDb must be a PostgreSQL identifier matching ^[A-Za-z_][A-Za-z0-9_$]{0,62}$"))
		} else if isReservedSystemDB(s) {
			line, col := lookupNodePos(doc, ptr+"/templateDb")
			diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, ptr+"/templateDb", fmt.Sprintf("x-aegis.evaluation.practiceClone.templateDb %q cannot target a system or primary database", s)))
		}
	} else if enabled {
		line, col := lookupNodePos(doc, ptr+"/templateDb")
		diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, ptr+"/templateDb", "x-aegis.evaluation.practiceClone.templateDb is required when enabled is true"))
	}
	return diags
}

func isReservedSystemDB(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "postgres", "template0", "template1", "aegis", "aegis_test", "aegis_prod", "production":
		return true
	default:
		return false
	}
}

func hasParentTraversal(normPath string) bool {
	for _, seg := range strings.Split(normPath, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func validateTicketContract(doc *parsedDoc, ptr string, raw any) []Diagnostic {
	m, ok := raw.(map[string]any)
	if !ok {
		line, col := lookupNodePos(doc, ptr)
		return []Diagnostic{newError(ErrExtensionShape, doc.Path, line, col, ptr, "x-aegis.ticketContract must be an object")}
	}
	var diags []Diagnostic
	for _, k := range sortedKeys(m) {
		kPtr := ptr + "/" + escapeJSONPointer(k)
		switch k {
		case "mode":
			s, ok := m[k].(string)
			if !ok || !allowedTicketMode[s] {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "x-aegis.ticketContract.mode must be 'freeform' or 'strict'"))
			}
		case "onMissing":
			s, ok := m[k].(string)
			if !ok || !allowedTicketOnMissing[s] {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "x-aegis.ticketContract.onMissing must be 'reject' or 'park_human'"))
			}
		default:
			line, col := lookupKeyPos(doc, kPtr)
			diags = append(diags, newError(ErrXAegisUnknownKey, doc.Path, line, col, kPtr, fmt.Sprintf("unknown ticketContract key %q", k)))
		}
	}
	return diags
}

func validateShiftWindow(doc *parsedDoc, ptr string, raw any) []Diagnostic {
	m, ok := raw.(map[string]any)
	if !ok {
		line, col := lookupNodePos(doc, ptr)
		return []Diagnostic{newError(ErrExtensionShape, doc.Path, line, col, ptr, "x-aegis.shiftWindow must be an object")}
	}
	var diags []Diagnostic
	hasStart, hasCutoff := false, false
	for _, k := range sortedKeys(m) {
		kPtr := ptr + "/" + escapeJSONPointer(k)
		switch k {
		case "timezone":
			s, ok := m[k].(string)
			if !ok || strings.TrimSpace(s) == "" {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "x-aegis.shiftWindow.timezone must be a non-empty IANA timezone"))
			} else if _, err := time.LoadLocation(strings.TrimSpace(s)); err != nil {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, fmt.Sprintf("x-aegis.shiftWindow.timezone %q is invalid: %v", s, err)))
			}
		case "dispatchStart":
			s, ok := m[k].(string)
			if !ok || !hhmmRe.MatchString(s) {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "x-aegis.shiftWindow.dispatchStart must be HH:MM (00:00..23:59)"))
			} else {
				hasStart = true
			}
		case "dispatchCutoff":
			s, ok := m[k].(string)
			if !ok || !hhmmRe.MatchString(s) {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "x-aegis.shiftWindow.dispatchCutoff must be HH:MM (00:00..23:59)"))
			} else {
				hasCutoff = true
			}
		case "weekdaysOnly":
			if _, ok := m[k].(bool); !ok {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "x-aegis.shiftWindow.weekdaysOnly must be a boolean"))
			}
		default:
			line, col := lookupKeyPos(doc, kPtr)
			diags = append(diags, newError(ErrXAegisUnknownKey, doc.Path, line, col, kPtr, fmt.Sprintf("unknown shiftWindow key %q", k)))
		}
	}
	if !hasStart || !hasCutoff {
		line, col := lookupNodePos(doc, ptr)
		diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, ptr, "x-aegis.shiftWindow requires both dispatchStart and dispatchCutoff"))
	}
	return diags
}

func validateRegressionGate(tree *Tree, doc *parsedDoc, ptr string, raw any) []Diagnostic {
	m, ok := raw.(map[string]any)
	if !ok {
		line, col := lookupNodePos(doc, ptr)
		return []Diagnostic{newError(ErrExtensionShape, doc.Path, line, col, ptr, "x-aegis.selfImprovement.regressionGate must be an object")}
	}
	var diags []Diagnostic
	for _, k := range sortedKeys(m) {
		kPtr := ptr + "/" + escapeJSONPointer(k)
		if !allowedRegressionGateKeys[k] {
			line, col := lookupKeyPos(doc, kPtr)
			diags = append(diags, newError(ErrXAegisUnknownKey, doc.Path, line, col, kPtr, fmt.Sprintf("unknown regressionGate key %q", k)))
		}
	}
	enabled := false
	if v := m["enabled"]; v != nil {
		b, ok := v.(bool)
		if !ok {
			line, col := lookupNodePos(doc, ptr+"/enabled")
			diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, ptr+"/enabled", "x-aegis.selfImprovement.regressionGate.enabled must be a boolean"))
		} else {
			enabled = b
		}
	}
	suiteSlug := ""
	if v := m["suiteSlug"]; v != nil {
		s, ok := v.(string)
		if !ok {
			line, col := lookupNodePos(doc, ptr+"/suiteSlug")
			diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, ptr+"/suiteSlug", "x-aegis.selfImprovement.regressionGate.suiteSlug must be a string"))
		} else {
			suiteSlug = strings.TrimSpace(s)
			if enabled && suiteSlug == "" {
				line, col := lookupNodePos(doc, ptr+"/suiteSlug")
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, ptr+"/suiteSlug", "x-aegis.selfImprovement.regressionGate.suiteSlug is required when enabled is true"))
			}
		}
	} else if enabled {
		line, col := lookupNodePos(doc, ptr+"/suiteSlug")
		diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, ptr+"/suiteSlug", "x-aegis.selfImprovement.regressionGate.suiteSlug is required when enabled is true"))
	}
	if enabled && suiteSlug != "" {
		exists := false
		if tree != nil && tree.BenchmarkSuites != nil {
			_, exists = tree.BenchmarkSuites[suiteSlug]
		}
		if !exists {
			line, col := lookupNodePos(doc, ptr+"/suiteSlug")
			diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, ptr+"/suiteSlug", fmt.Sprintf("x-aegis.selfImprovement.regressionGate.suiteSlug %q does not reference a suite under benchmarks/", suiteSlug)))
		}
	}
	if v := m["maxCandidates"]; v != nil {
		n, isInt := toInt64(v)
		if !isInt || n < 1 || n > 3 {
			line, col := lookupNodePos(doc, ptr+"/maxCandidates")
			diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, ptr+"/maxCandidates", "x-aegis.selfImprovement.regressionGate.maxCandidates must be an integer in [1, 3]"))
		}
	}
	if v := m["minScoreDelta"]; v != nil {
		n, isNum := toFloat64(v)
		if !isNum || math.IsNaN(n) || math.IsInf(n, 0) || n < -1 || n > 1 {
			line, col := lookupNodePos(doc, ptr+"/minScoreDelta")
			diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, ptr+"/minScoreDelta", "x-aegis.selfImprovement.regressionGate.minScoreDelta must be a number in [-1, 1]"))
		}
	}
	if v := m["maxRegressions"]; v != nil {
		n, isInt := toInt64(v)
		if !isInt || n < 0 {
			line, col := lookupNodePos(doc, ptr+"/maxRegressions")
			diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, ptr+"/maxRegressions", "x-aegis.selfImprovement.regressionGate.maxRegressions must be an integer >= 0"))
		}
	}
	if v := m["evalBudgetUSD"]; v != nil {
		n, isNum := toFloat64(v)
		if !isNum || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n > 1000 {
			line, col := lookupNodePos(doc, ptr+"/evalBudgetUSD")
			diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, ptr+"/evalBudgetUSD", "x-aegis.selfImprovement.regressionGate.evalBudgetUSD must be a number in [0, 1000]"))
		}
	}
	return diags
}

func validateBudget(doc *parsedDoc, ptr string, raw any, errCode string) []Diagnostic {
	m, ok := raw.(map[string]any)
	if !ok {
		line, col := lookupNodePos(doc, ptr)
		return []Diagnostic{newError(errCode, doc.Path, line, col, ptr, "budget must be an object")}
	}
	var diags []Diagnostic
	for _, k := range sortedKeys(m) {
		kPtr := ptr + "/" + escapeJSONPointer(k)
		if !allowedBudgetKeys[k] {
			line, col := lookupKeyPos(doc, kPtr)
			diags = append(diags, newError(ErrXAegisUnknownKey, doc.Path, line, col, kPtr, fmt.Sprintf("unknown budget key %q", k)))
			continue
		}
		v := m[k]
		switch k {
		case "maxUsdPerTask":
			n, ok := toFloat64(v)
			if !ok || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n > 100000 {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(errCode, doc.Path, line, col, kPtr, "maxUsdPerTask must be a number in [0, 100000]"))
			}
		case "maxRunsPerTask":
			n, ok := toInt64(v)
			if !ok || n < 1 || n > 1000 {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(errCode, doc.Path, line, col, kPtr, "maxRunsPerTask must be an integer in [1, 1000]"))
			}
		case "maxDepth":
			n, ok := toInt64(v)
			if !ok || n < 0 || n > 3 {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(errCode, doc.Path, line, col, kPtr, "maxDepth must be an integer in [0, 3]"))
			}
		}
	}
	return diags
}

func validateSelfImprovement(tree *Tree, doc *parsedDoc, ptr string, raw any) []Diagnostic {
	m, ok := raw.(map[string]any)
	if !ok {
		line, col := lookupNodePos(doc, ptr)
		return []Diagnostic{newError(ErrExtensionShape, doc.Path, line, col, ptr, "x-aegis.selfImprovement must be an object")}
	}
	var diags []Diagnostic
	for _, k := range sortedKeys(m) {
		kPtr := ptr + "/" + escapeJSONPointer(k)
		if !allowedSelfImpKeys[k] {
			line, col := lookupKeyPos(doc, kPtr)
			diags = append(diags, newError(ErrXAegisUnknownKey, doc.Path, line, col, kPtr, fmt.Sprintf("unknown selfImprovement key %q", k)))
		}
	}
	mode, hasMode := m["mode"].(string)
	if !hasMode || !allowedSelfImpMode[mode] {
		line, col := lookupNodePos(doc, ptr+"/mode")
		diags = append(diags, newError(ErrSelfImprovementMode, doc.Path, line, col, ptr+"/mode", "selfImprovement.mode must be 'definition_pr' or 'console_proposal'"))
	}
	if v, ok := m["failedRunThreshold"]; ok {
		n, isInt := toInt64(v)
		if !isInt || n < 1 || n > 50 {
			line, col := lookupNodePos(doc, ptr+"/failedRunThreshold")
			diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, ptr+"/failedRunThreshold", "failedRunThreshold must be an integer in [1, 50]"))
		}
	}
	if v, ok := m["auto"]; ok {
		if _, isBool := v.(bool); !isBool {
			line, col := lookupNodePos(doc, ptr+"/auto")
			diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, ptr+"/auto", "auto must be true or false"))
		}
	}
	if v, ok := m["budgetUSD"]; ok {
		n, isNum := toFloat64(v)
		if !isNum || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n > 1000 {
			line, col := lookupNodePos(doc, ptr+"/budgetUSD")
			diags = append(diags, newError(ErrBudgetBounds, doc.Path, line, col, ptr+"/budgetUSD", "budgetUSD must be a number in [0, 1000]"))
		}
	}
	revType, hasRevType := m["reviewerType"].(string)
	if _, exists := m["reviewerType"]; exists && (!hasRevType || !allowedReviewerType[revType]) {
		line, col := lookupNodePos(doc, ptr+"/reviewerType")
		diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, ptr+"/reviewerType", "reviewerType must be one of admins, team, custom, none"))
	}
	rawEmails, hasEmails := m["reviewerEmails"]
	if revType == "custom" {
		arr, ok := rawEmails.([]any)
		if !hasEmails || !ok || len(arr) == 0 {
			line, col := lookupNodePos(doc, ptr+"/reviewerEmails")
			diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, ptr+"/reviewerEmails", "reviewerEmails is required when reviewerType is 'custom'"))
		} else {
			for i, item := range arr {
				if s, ok := item.(string); !ok || strings.TrimSpace(s) == "" {
					p := fmt.Sprintf("%s/reviewerEmails/%d", ptr, i)
					line, col := lookupNodePos(doc, p)
					diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, p, "reviewerEmails entries must be non-empty strings"))
				}
			}
		}
	} else if hasEmails && rawEmails != nil {
		if arr, ok := rawEmails.([]any); ok && len(arr) > 0 {
			line, col := lookupNodePos(doc, ptr+"/reviewerEmails")
			diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, ptr+"/reviewerEmails", "reviewerEmails is only allowed when reviewerType is 'custom'"))
		}
	}
	if v, ok := m["regressionGate"]; ok && v != nil {
		diags = append(diags, validateRegressionGate(tree, doc, ptr+"/regressionGate", v)...)
	}
	return diags
}

func validateJudgeObject(doc *parsedDoc, ptr string, raw any, requireAll bool) []Diagnostic {
	m, ok := raw.(map[string]any)
	if !ok {
		line, col := lookupNodePos(doc, ptr)
		return []Diagnostic{newError(ErrExtensionShape, doc.Path, line, col, ptr, "judge configuration must be an object")}
	}
	var diags []Diagnostic
	for _, k := range sortedKeys(m) {
		kPtr := ptr + "/" + escapeJSONPointer(k)
		if !allowedJudgeDefaultsKeys[k] {
			line, col := lookupKeyPos(doc, kPtr)
			diags = append(diags, newError(ErrXAegisUnknownKey, doc.Path, line, col, kPtr, fmt.Sprintf("unknown judge key %q", k)))
			continue
		}
		if s, ok := m[k].(string); !ok || strings.TrimSpace(s) == "" {
			line, col := lookupNodePos(doc, kPtr)
			diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, fmt.Sprintf("judge.%s must be a non-empty string", k)))
		}
	}
	if requireAll {
		for _, req := range []string{"provider", "model", "route"} {
			if _, ok := m[req]; !ok {
				line, col := lookupNodePos(doc, ptr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, ptr+"/"+req, fmt.Sprintf("scorer x-aegis.judge requires %q", req)))
			}
		}
	}
	return diags
}

func validateEvaluationObject(doc *parsedDoc, ptr string, raw any) []Diagnostic {
	m, ok := raw.(map[string]any)
	if !ok {
		line, col := lookupNodePos(doc, ptr)
		return []Diagnostic{newError(ErrExtensionShape, doc.Path, line, col, ptr, "evaluation must be an object")}
	}
	var diags []Diagnostic
	for _, k := range sortedKeys(m) {
		kPtr := ptr + "/" + escapeJSONPointer(k)
		if !allowedEvaluationKeys[k] {
			line, col := lookupKeyPos(doc, kPtr)
			diags = append(diags, newError(ErrXAegisUnknownKey, doc.Path, line, col, kPtr, fmt.Sprintf("unknown evaluation key %q", k)))
			continue
		}
		switch k {
		case "scorerBudgetUsd", "benchmarkBudgetUsd":
			n, ok := toFloat64(m[k])
			if !ok || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrBudgetBounds, doc.Path, line, col, kPtr, fmt.Sprintf("evaluation.%s must be a non-negative number", k)))
			}
		case "maxParallel":
			n, ok := toInt64(m[k])
			if !ok || n < 1 {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "evaluation.maxParallel must be an integer >= 1"))
			}
		case "practiceClone":
			diags = append(diags, validatePracticeClone(doc, kPtr, m[k])...)
		}
	}
	return diags
}

func validateMetricsObject(doc *parsedDoc, ptr string, raw any) []Diagnostic {
	m, ok := raw.(map[string]any)
	if !ok {
		line, col := lookupNodePos(doc, ptr)
		return []Diagnostic{newError(ErrExtensionShape, doc.Path, line, col, ptr, "metrics must be an object")}
	}
	var diags []Diagnostic
	for _, k := range sortedKeys(m) {
		kPtr := ptr + "/" + escapeJSONPointer(k)
		if !allowedMetricsKeys[k] {
			line, col := lookupKeyPos(doc, kPtr)
			diags = append(diags, newError(ErrXAegisUnknownKey, doc.Path, line, col, kPtr, fmt.Sprintf("unknown metrics key %q", k)))
			continue
		}
		switch k {
		case "platformHourlyRateUSD":
			n, ok := toFloat64(m[k])
			if !ok || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
				line, col := lookupNodePos(doc, kPtr)
				diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "metrics.platformHourlyRateUSD must be a non-negative number"))
			}
		case "agentLogins":
			if _, ok := m[k].(map[string]any); !ok {
				if _, isArr := m[k].([]any); !isArr {
					line, col := lookupNodePos(doc, kPtr)
					diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, kPtr, "metrics.agentLogins must be an object or array"))
				}
			}
		}
	}
	return diags
}

func validateRouterDoc(doc *parsedDoc) []Diagnostic {
	var diags []Diagnostic
	m, ok := doc.Data.(map[string]any)
	if !ok {
		line, col := lookupNodePos(doc, "")
		return []Diagnostic{newError(ErrExtensionShape, doc.Path, line, col, "", "router file must be a YAML mapping containing only x-aegis")}
	}
	for _, k := range sortedKeys(m) {
		if k != "x-aegis" {
			ptr := "/" + escapeJSONPointer(k)
			line, col := lookupKeyPos(doc, ptr)
			diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, ptr, fmt.Sprintf("router file may only contain top-level key 'x-aegis', got %q", k)))
		}
	}
	rawXA, exists := m["x-aegis"]
	if !exists {
		return append(diags, newError(ErrExtensionShape, doc.Path, 1, 1, "/x-aegis", "router file must contain 'x-aegis'"))
	}
	xa, ok := rawXA.(map[string]any)
	if !ok {
		line, col := lookupNodePos(doc, "/x-aegis")
		return append(diags, newError(ErrExtensionShape, doc.Path, line, col, "/x-aegis", "router x-aegis must be an object"))
	}
	for _, k := range sortedKeys(xa) {
		if !allowedRouterXAegisKeys[k] {
			ptr := "/x-aegis/" + escapeJSONPointer(k)
			line, col := lookupKeyPos(doc, ptr)
			diags = append(diags, newError(ErrXAegisUnknownKey, doc.Path, line, col, ptr, fmt.Sprintf("unknown router x-aegis key %q", k)))
		}
	}
	rType, hasType := xa["type"].(string)
	if !hasType || (rType != "prompt" && rType != "complexity") {
		line, col := lookupNodePos(doc, "/x-aegis/type")
		diags = append(diags, newError(ErrRouterRuleInvalid, doc.Path, line, col, "/x-aegis/type", "router type must be 'prompt' or 'complexity'"))
	}
	if def, ok := xa["default"].(string); !ok || strings.TrimSpace(def) == "" {
		line, col := lookupNodePos(doc, "/x-aegis/default")
		diags = append(diags, newError(ErrRouterTarget, doc.Path, line, col, "/x-aegis/default", "router default model is required and must be a non-empty string"))
	}
	if eng, exists := xa["engine"]; exists {
		if s, ok := eng.(string); !ok || !allowedEngines[s] {
			line, col := lookupNodePos(doc, "/x-aegis/engine")
			diags = append(diags, newError(ErrEngineOrProfileUnknown, doc.Path, line, col, "/x-aegis/engine", fmt.Sprintf("unknown router engine %v", eng)))
		}
	}
	if rl, exists := xa["reasoningLevel"]; exists {
		if s, ok := rl.(string); !ok || !allowedReasoning[s] {
			line, col := lookupNodePos(doc, "/x-aegis/reasoningLevel")
			diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, "/x-aegis/reasoningLevel", "router reasoningLevel must be one of low, medium, high"))
		}
	}
	if routing, exists := xa["routing"]; exists {
		switch rType {
		case "prompt":
			arr, ok := routing.([]any)
			if !ok {
				line, col := lookupNodePos(doc, "/x-aegis/routing")
				diags = append(diags, newError(ErrRouterRuleInvalid, doc.Path, line, col, "/x-aegis/routing", "prompt router routing must be an array of {description, model}"))
			} else {
				for i, item := range arr {
					em, ok := item.(map[string]any)
					p := fmt.Sprintf("/x-aegis/routing/%d", i)
					if !ok {
						line, col := lookupNodePos(doc, p)
						diags = append(diags, newError(ErrRouterRuleInvalid, doc.Path, line, col, p, "routing entry must be an object"))
						continue
					}
					if d, ok := em["description"].(string); !ok || strings.TrimSpace(d) == "" {
						line, col := lookupNodePos(doc, p+"/description")
						diags = append(diags, newError(ErrRouterRuleInvalid, doc.Path, line, col, p+"/description", "routing entry requires non-empty description"))
					}
					if mod, ok := em["model"].(string); !ok || strings.TrimSpace(mod) == "" {
						line, col := lookupNodePos(doc, p+"/model")
						diags = append(diags, newError(ErrRouterTarget, doc.Path, line, col, p+"/model", "routing entry requires non-empty model"))
					}
				}
			}
		case "complexity":
			rm, ok := routing.(map[string]any)
			if !ok {
				line, col := lookupNodePos(doc, "/x-aegis/routing")
				diags = append(diags, newError(ErrRouterRuleInvalid, doc.Path, line, col, "/x-aegis/routing", "complexity router routing must be an object with easy/medium/hard keys"))
			} else {
				for _, k := range sortedKeys(rm) {
					p := "/x-aegis/routing/" + escapeJSONPointer(k)
					if !allowedComplexity[k] {
						line, col := lookupKeyPos(doc, p)
						diags = append(diags, newError(ErrRouterRuleInvalid, doc.Path, line, col, p, fmt.Sprintf("invalid complexity routing key %q", k)))
						continue
					}
					if s, ok := rm[k].(string); !ok || strings.TrimSpace(s) == "" {
						line, col := lookupNodePos(doc, p)
						diags = append(diags, newError(ErrRouterTarget, doc.Path, line, col, p, "complexity routing value must be a non-empty model string"))
					}
				}
			}
		}
	}
	if rules, exists := xa["rules"]; exists {
		arr, ok := rules.([]any)
		if !ok {
			line, col := lookupNodePos(doc, "/x-aegis/rules")
			diags = append(diags, newError(ErrRouterRuleInvalid, doc.Path, line, col, "/x-aegis/rules", "router rules must be an array"))
		} else {
			for i, item := range arr {
				rm, ok := item.(map[string]any)
				p := fmt.Sprintf("/x-aegis/rules/%d", i)
				if !ok {
					line, col := lookupNodePos(doc, p)
					diags = append(diags, newError(ErrRouterRuleInvalid, doc.Path, line, col, p, "router rule must be an object"))
					continue
				}
				for _, k := range sortedKeys(rm) {
					if !allowedRouterRuleKeys[k] {
						kp := p + "/" + escapeJSONPointer(k)
						line, col := lookupKeyPos(doc, kp)
						diags = append(diags, newError(ErrRouterRuleInvalid, doc.Path, line, col, kp, fmt.Sprintf("unknown router rule key %q", k)))
					}
				}
				if mod, ok := rm["model"].(string); !ok || strings.TrimSpace(mod) == "" {
					line, col := lookupNodePos(doc, p+"/model")
					diags = append(diags, newError(ErrRouterTarget, doc.Path, line, col, p+"/model", "router rule requires non-empty model"))
				}
				if eng, exists := rm["engine"]; exists {
					if s, ok := eng.(string); !ok || !allowedEngines[s] {
						line, col := lookupNodePos(doc, p+"/engine")
						diags = append(diags, newError(ErrEngineOrProfileUnknown, doc.Path, line, col, p+"/engine", fmt.Sprintf("unknown router rule engine %v", eng)))
					}
				}
				if rl, exists := rm["reasoningLevel"]; exists {
					if s, ok := rl.(string); !ok || !allowedReasoning[s] {
						line, col := lookupNodePos(doc, p+"/reasoningLevel")
						diags = append(diags, newError(ErrExtensionShape, doc.Path, line, col, p+"/reasoningLevel", "router rule reasoningLevel must be low, medium, or high"))
					}
				}
				if tv, exists := rm["tier"]; exists {
					s, ok := tv.(string)
					s = strings.ToLower(strings.TrimSpace(s))
					if !ok || (s != "local" && s != "cloud") {
						line, col := lookupNodePos(doc, p+"/tier")
						diags = append(diags, newError(ErrRouterRuleInvalid, doc.Path, line, col, p+"/tier", "router rule tier must be 'local' or 'cloud'"))
					}
				}
				if when, exists := rm["when"]; exists {
					wm, ok := when.(map[string]any)
					if !ok {
						line, col := lookupNodePos(doc, p+"/when")
						diags = append(diags, newError(ErrRouterRuleInvalid, doc.Path, line, col, p+"/when", "router rule when must be an object"))
					} else {
						for _, wk := range sortedKeys(wm) {
							wp := p + "/when/" + escapeJSONPointer(wk)
							if !allowedRouterWhenKeys[wk] {
								line, col := lookupKeyPos(doc, wp)
								diags = append(diags, newError(ErrRouterRuleInvalid, doc.Path, line, col, wp, fmt.Sprintf("unknown router rule when key %q", wk)))
								continue
							}
							if !isStringOrStringSlice(wm[wk]) {
								line, col := lookupNodePos(doc, wp)
								diags = append(diags, newError(ErrRouterRuleInvalid, doc.Path, line, col, wp, "router rule when value must be a string or string array"))
							} else if wk == "complexity" && !complexityWhenAllowed(wm[wk]) {
								line, col := lookupNodePos(doc, wp)
								diags = append(diags, newError(ErrRouterRuleInvalid, doc.Path, line, col, wp, "router rule when.complexity must be easy, medium, or hard"))
							}
						}
					}
				}
			}
		}
	}
	return diags
}

func complexityWhenAllowed(v any) bool {
	switch t := v.(type) {
	case string:
		return allowedComplexity[t]
	case []any:
		for _, item := range t {
			s, ok := item.(string)
			if !ok || !allowedComplexity[s] {
				return false
			}
		}
		return true
	}
	return false
}

func isStringOrStringSlice(v any) bool {
	if _, ok := v.(string); ok {
		return true
	}
	if arr, ok := v.([]any); ok {
		for _, item := range arr {
			if _, ok := item.(string); !ok {
				return false
			}
		}
		return true
	}
	return false
}

func toFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint64:
		return float64(n), true
	default:
		return 0, false
	}
}

func toInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case uint64:
		if n > math.MaxInt64 {
			return 0, false
		}
		return int64(n), true
	case float64:
		if math.Trunc(n) != n || math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		return int64(n), true
	default:
		return 0, false
	}
}
