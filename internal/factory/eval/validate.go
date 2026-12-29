package eval

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing/fstest"
	"time"

	"github.com/aegis/aegis/internal/factory/definition"
	"gopkg.in/yaml.v3"
)

var sha40Re = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)

// Label is one allowed classification of a scorer.
type Label struct {
	Value       string  `json:"value"`
	Score       float64 `json:"score"`
	Description string  `json:"description,omitempty"`
}

// DeterministicRule is one local check of an x-aegis.evaluator: deterministic scorer (B6).
type DeterministicRule struct {
	Type          string `json:"type"`                      // regex_match | json_schema | exit_code | required_artifact | diff_max_added | forbidden_paths_clean
	Pattern       string `json:"pattern,omitempty"`         // regex_match
	Artifact      string `json:"artifact,omitempty"`        // required_artifact
	Schema        string `json:"schema,omitempty"`          // json_schema (compact JSON schema object / string)
	ExitCode      *int   `json:"exit_code,omitempty"`       // exit_code
	MaxAddedLines *int   `json:"max_added_lines,omitempty"` // diff_max_added
	PassLabel     string `json:"pass_label,omitempty"`
	FailLabel     string `json:"fail_label,omitempty"`
	Reason        string `json:"reason,omitempty"`
}

// JudgeDecl is the {provider, model, route} declaration in x-aegis.judge / judgeDefaults.
type JudgeDecl struct {
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	Route    string `json:"route,omitempty"`
}

// JudgeRoute is one entry of AEGIS_EVAL_JUDGE_ROUTES.
type JudgeRoute struct {
	Provider         string  `json:"provider"`
	BaseURL          string  `json:"base_url"`
	APIKeyEnv        string  `json:"api_key_env"`
	Model            string  `json:"model"`
	Residency        string  `json:"residency,omitempty"` // local | cloud
	TimeoutMS        int     `json:"timeout_ms"`
	MaxOutputTokens  int     `json:"max_output_tokens"`
	InputUSDPerMTok  float64 `json:"input_usd_per_mtok"`
	OutputUSDPerMTok float64 `json:"output_usd_per_mtok"`
}

// JudgeSpec is a fully resolved judge call target.
type JudgeSpec struct {
	JudgeDecl
	BaseURL          string
	APIKeyEnv        string
	Residency        string
	Timeout          time.Duration
	MaxOutputTokens  int
	InputUSDPerMTok  float64
	OutputUSDPerMTok float64
}

// CompiledScorer is the F18 runtime view of scorers/<slug>/scorer.md.
type CompiledScorer struct {
	Slug          string
	Name          string
	Description   string
	SHA256        string
	TargetKind    string
	Workers       []string
	Stages        []string
	ScopeMode     string
	Output        string
	Labels        []Label
	LabelByValue  map[string]Label
	PassingScore  float64
	SamplingRate  float64
	Model         string
	Runner        string
	Extends       bool
	Evaluator     string // llm (default) | deterministic | groundedness
	Rules         []DeterministicRule
	Groundedness  *GroundednessConfig
	Rubric        string
	Judge         *JudgeDecl
	BudgetMaxUSD  *float64
	Enabled       bool
	JudgeResolved bool
	ResolvedJudge JudgeSpec
	JudgeError    string
}

// CompiledTask is the F18 runtime view of benchmarks/<suite>/tasks/<slug>.yaml.
type CompiledTask struct {
	Slug             string
	Title            string
	Prompt           string
	SuccessCriteria  string
	Tags             []string
	StartingRepoRefs []any
	HiddenTests      *definition.HiddenTests
	Harness          *TaskEvalHarness
	SHA256           string
	Position         int
}

// BenchConfig is one configuration variant in a benchmark suite.
type BenchConfig struct {
	Name    string
	Workers []definition.BenchmarkWorkerOverride
	XAegis  map[string]any
	Runner  string
	Branch  string
}

// PracticeCloneSpec configures ephemeral DB practice clones (B8, default off).
type PracticeCloneSpec struct {
	Enabled    bool   `json:"enabled"`
	TemplateDB string `json:"templateDb,omitempty"`
}

// CompiledSuite is the F18 runtime view of benchmarks/<suite>/suite.yaml + tasks.
type CompiledSuite struct {
	ID                 string
	Slug               string
	Name               string
	Description        string
	TargetKind         string
	TargetRef          string
	SHA256             string
	Configurations     []BenchConfig
	CorrectnessScorer  *definition.CorrectnessScorer
	Tasks              []CompiledTask
	TaskBySlug         map[string]CompiledTask
	MaxParallel        int
	BenchmarkBudgetUSD float64
	PracticeClone      PracticeCloneSpec
	Manifest           map[string]any
}

// CompiledDefinition bundles all F18 artifacts compiled from an immutable F15 snapshot.
type CompiledDefinition struct {
	SnapshotID         string
	FactoryID          string
	WorkspaceID        string
	FactoryXAegis      map[string]any
	ScorerDefaults     *definition.ScorerDefaults
	Scorers            map[string]*CompiledScorer
	Suites             map[string]*CompiledSuite
	Warnings           []definition.Diagnostic
	DefaultJudgeBudget float64
}

// ValidateSnapshot runs the canonical F15 validator (D1/R25) and then compiles
// F18 scorer/benchmark artifacts. Extensions owned by F18 (x-aegis.evaluator,
// x-aegis.evaluation.practiceClone) are stripped from the copy handed to F15 so
// the canonical validator never rejects them, and validated here instead.
func ValidateSnapshot(snap definition.Snapshot, opts definition.Options) (*CompiledDefinition, []definition.Diagnostic) {
	return ValidateSnapshotWithEnv(snap, opts, os.Environ())
}

// ValidateSnapshotWithEnv compiles F18 artifacts using an explicit judge/budget
// environment (used by the service and tests so resolution is deterministic).
func ValidateSnapshotWithEnv(snap definition.Snapshot, opts definition.Options, env []string) (*CompiledDefinition, []definition.Diagnostic) {
	tree, parseDiags := definition.Parse(snap.Files)
	cleanFiles, stripDiags := stripF18Extensions(snap.Files)
	allDiags := append(append([]definition.Diagnostic{}, parseDiags...), stripDiags...)
	if !hasDiagErrors(allDiags) && tree != nil {
		opts.WorkspaceID = snap.WorkspaceID
		res, diags := definition.Validate(mapFS(cleanFiles), opts)
		allDiags = append(allDiags, diags...)
		_ = res
	}
	if hasDiagErrors(allDiags) || tree == nil {
		return nil, allDiags
	}
	return compileDefinition(snap, tree, cleanFiles, allDiags, env)
}

// ValidateFiles validates raw tree files (used by F15/F18 hooks and tests).
func ValidateFiles(files []definition.File, opts definition.Options) (*CompiledDefinition, []definition.Diagnostic) {
	return ValidateSnapshot(definition.Snapshot{Files: files}, opts)
}

func hasDiagErrors(diags []definition.Diagnostic) bool {
	for _, d := range diags {
		if d.Severity == definition.SeverityError {
			return true
		}
	}
	return false
}

func mapFS(files []definition.File) fstest.MapFS {
	m := make(fstest.MapFS, len(files))
	for _, f := range files {
		m[f.Path] = &fstest.MapFile{Data: []byte(f.Content)}
	}
	return m
}

// stripF18Extensions removes only the two x-aegis keys registered by F18 B6/B8
// that the F15 validator registry does not yet know. All other unknown keys
// remain and are rejected with E0303_XAEGIS_UNKNOWN_KEY.
func stripF18Extensions(files []definition.File) ([]definition.File, []definition.Diagnostic) {
	out := make([]definition.File, 0, len(files))
	var diags []definition.Diagnostic
	for _, f := range files {
		content := f.Content
		switch {
		case strings.HasPrefix(f.Path, "scorers/") && strings.HasSuffix(f.Path, "/scorer.md"):
			fm, body, rest, ok := splitF18Frontmatter(content)
			if ok {
				var doc map[string]any
				if err := yaml.Unmarshal([]byte(fm), &doc); err == nil {
					if xa, ok := doc["x-aegis"].(map[string]any); ok {
						if _, has := xa["evaluator"]; has {
							if d := checkEvaluatorShape(xa["evaluator"]); d != "" {
								diags = append(diags, definition.Diagnostic{
									Severity: definition.SeverityError, Code: definition.ErrExtensionShape,
									Path: f.Path, Line: 1, Column: 1, Pointer: "/x-aegis/evaluator", Message: d,
								})
							}
							delete(xa, "evaluator")
						}
						clean, err := yaml.Marshal(doc)
						if err == nil {
							content = "---\n" + string(clean) + "---\n" + body + rest
						}
					}
				}
			}
		case f.Path == "factory.yaml":
			var doc map[string]any
			if err := yaml.Unmarshal([]byte(content), &doc); err == nil {
				if xa, ok := doc["x-aegis"].(map[string]any); ok {
					if ev, ok := xa["evaluation"].(map[string]any); ok {
						if _, has := ev["practiceClone"]; has {
							if d := checkPracticeCloneShape(ev["practiceClone"]); d != "" {
								diags = append(diags, definition.Diagnostic{
									Severity: definition.SeverityError, Code: definition.ErrExtensionShape,
									Path: f.Path, Line: 1, Column: 1, Pointer: "/x-aegis/evaluation/practiceClone", Message: d,
								})
							}
							delete(ev, "practiceClone")
						}
						clean, err := yaml.Marshal(doc)
						if err == nil {
							content = string(clean)
						}
					}
				}
			}
		}
		out = append(out, definition.File{Path: f.Path, SHA256: f.SHA256, MediaType: f.MediaType, Content: content})
	}
	return out, diags
}

func splitF18Frontmatter(content string) (fm, body, rest string, ok bool) {
	norm := strings.ReplaceAll(content, "\r\n", "\n")
	if !strings.HasPrefix(norm, "---\n") {
		return "", "", content, false
	}
	rest = norm[4:]
	idx := strings.Index(rest, "\n---\n")
	if idx < 0 {
		return "", "", content, false
	}
	return rest[:idx], rest[idx+5:], "", true
}

func checkEvaluatorShape(v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return "x-aegis.evaluator must be an object"
	}
	mode, _ := m["mode"].(string)
	if mode != "llm" && mode != "deterministic" && mode != "groundedness" {
		return "x-aegis.evaluator.mode must be 'llm', 'deterministic', or 'groundedness'"
	}
	if mode == "groundedness" {
		if g, has := m["groundedness"]; has {
			gm, ok := g.(map[string]any)
			if !ok {
				return "x-aegis.evaluator.groundedness must be an object"
			}
			if mc, has := gm["max_evidence_chars"]; has {
				n, ok := floatVal(mc)
				if !ok || n < 1 || math.Trunc(n) != n {
					return "x-aegis.evaluator.groundedness.max_evidence_chars must be a positive integer"
				}
			}
		}
		return ""
	}
	if rules, has := m["rules"]; has {
		arr, ok := rules.([]any)
		if !ok || len(arr) == 0 {
			return "x-aegis.evaluator.rules must be a non-empty array"
		}
		for i, item := range arr {
			rm, ok := item.(map[string]any)
			if !ok {
				return fmt.Sprintf("evaluator.rules[%d] must be an object", i)
			}
			typ, _ := rm["type"].(string)
			switch typ {
			case "regex_match":
				p, _ := rm["pattern"].(string)
				if p == "" {
					return fmt.Sprintf("evaluator.rules[%d].pattern is required for regex_match", i)
				}
				if _, err := regexp.Compile(p); err != nil {
					return fmt.Sprintf("evaluator.rules[%d].pattern is invalid regex: %v", i, err)
				}
			case "required_artifact":
				if a, _ := rm["artifact"].(string); a == "" {
					return fmt.Sprintf("evaluator.rules[%d].artifact is required", i)
				}
			case "exit_code":
				if _, ok := rm["exit_code"]; !ok {
					return fmt.Sprintf("evaluator.rules[%d].exit_code is required", i)
				}
				switch rm["exit_code"].(type) {
				case int, int64, float64:
				default:
					return fmt.Sprintf("evaluator.rules[%d].exit_code must be an integer", i)
				}
			case "json_schema":
				if s, _ := rm["schema"].(string); s == "" {
					return fmt.Sprintf("evaluator.rules[%d].schema is required", i)
				}
			case "diff_max_added":
				n, ok := floatVal(rm["max_added_lines"])
				if !ok || n < 1 || math.Trunc(n) != n {
					return fmt.Sprintf("evaluator.rules[%d].max_added_lines must be a positive integer", i)
				}
			case "forbidden_paths_clean", "harness_passed":
				// Checks trusted _verify.forbidden_ok == true.
			default:
				return fmt.Sprintf("unknown evaluator rule type %q", typ)
			}
		}
	} else if mode == "deterministic" {
		return "x-aegis.evaluator.rules is required when mode is 'deterministic'"
	}
	return ""
}

func checkPracticeCloneShape(v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return "x-aegis.evaluation.practiceClone must be an object"
	}
	for k, val := range m {
		switch k {
		case "enabled":
			if _, ok := val.(bool); !ok {
				return "practiceClone.enabled must be a boolean"
			}
		case "templateDb":
			s, ok := val.(string)
			if !ok || !practiceTemplateIDRe.MatchString(strings.TrimSpace(s)) {
				return "practiceClone.templateDb must be a valid PostgreSQL identifier"
			}
			switch strings.ToLower(strings.TrimSpace(s)) {
			case "postgres", "template0", "template1", "aegis", "aegis_test", "aegis_prod", "production":
				return "practiceClone.templateDb cannot target a system or primary database"
			}
		default:
			return fmt.Sprintf("unknown practiceClone key %q", k)
		}
	}
	return ""
}

func compileDefinition(snap definition.Snapshot, tree *definition.Tree, cleanFiles []definition.File, diags []definition.Diagnostic, env []string) (*CompiledDefinition, []definition.Diagnostic) {
	def := &CompiledDefinition{
		SnapshotID:     snap.ID,
		FactoryID:      snap.FactoryID,
		WorkspaceID:    snap.WorkspaceID,
		FactoryXAegis:  tree.Factory.XAegis,
		ScorerDefaults: tree.Factory.ScorerDefaults,
		Scorers:        make(map[string]*CompiledScorer),
		Suites:         make(map[string]*CompiledSuite),
	}
	byPath := make(map[string]string, len(snap.Files))
	for _, f := range snap.Files {
		byPath[f.Path] = f.Content
	}

	// Scorers
	for slug, sc := range tree.Scorers {
		compiled := compileScorer(slug, sc, byPath[sc.Path], def)
		def.Scorers[slug] = compiled
	}
	// Benchmarks
	for slug, suite := range tree.BenchmarkSuites {
		compiled := compileSuite(slug, suite, byPath, def)
		def.Suites[slug] = compiled
	}
	// Resolve judges and budgets for every scorer (§4.2, D4).
	for _, sc := range def.Scorers {
		resolveScorerJudge(sc, def, env)
	}
	for _, d := range diags {
		if d.Severity == definition.SeverityWarning {
			def.Warnings = append(def.Warnings, d)
		}
	}
	return def, diags
}

func compileScorer(slug string, sc definition.Scorer, content string, def *CompiledDefinition) *CompiledScorer {
	out := &CompiledScorer{
		Slug: slug, Name: sc.Name, Description: sc.Description,
		SHA256: sha256Hex(content), Workers: sc.Workers, Stages: sc.Stages,
		ScopeMode: sc.ScopeMode, Output: sc.Output, Rubric: sc.Body,
		Model: sc.Model, Runner: sc.Runner, Extends: sc.Extends != nil,
		SamplingRate: 100, Evaluator: "llm", Enabled: true,
	}
	if out.Output == "" {
		out.Output = "classification"
	}
	switch {
	case out.ScopeMode != "":
		out.TargetKind = TargetTask
	case len(out.Workers) > 0:
		out.TargetKind = TargetWorker
	case len(out.Stages) > 0:
		out.TargetKind = TargetStage
	}
	if sc.PassingScore != nil {
		out.PassingScore = *sc.PassingScore
	}
	if sc.SamplingRate != nil {
		out.SamplingRate = *sc.SamplingRate
	}
	out.LabelByValue = make(map[string]Label, len(sc.Labels))
	for _, l := range sc.Labels {
		lab := Label{Value: l.Value, Score: l.Score, Description: l.Description}
		out.Labels = append(out.Labels, lab)
		out.LabelByValue[l.Value] = lab
	}
	// Judge declaration + budget + deterministic evaluator from raw frontmatter.
	if fm, _, _, ok := splitF18Frontmatter(content); ok {
		var doc map[string]any
		if yaml.Unmarshal([]byte(fm), &doc) == nil {
			xa, _ := doc["x-aegis"].(map[string]any)
			if j, ok := xa["judge"].(map[string]any); ok {
				out.Judge = &JudgeDecl{
					Provider: strVal(j["provider"]), Model: strVal(j["model"]), Route: strVal(j["route"]),
				}
			}
			if b, ok := xa["budget"].(map[string]any); ok {
				if n, ok := floatVal(b["maxUsdPerTask"]); ok {
					out.BudgetMaxUSD = &n
				}
			}
			if ev, ok := xa["evaluator"].(map[string]any); ok {
				if mode, _ := ev["mode"].(string); mode == "deterministic" {
					out.Evaluator = "deterministic"
				} else if mode == "groundedness" {
					out.Evaluator = "groundedness"
					gc := &GroundednessConfig{RequireEvidence: true, MaxEvidenceChars: DefaultMaxEvidenceChars}
					if gm, ok := ev["groundedness"].(map[string]any); ok {
						if b, ok := gm["require_evidence"].(bool); ok {
							gc.RequireEvidence = b
						}
						if n, ok := intVal(gm["max_evidence_chars"]); ok && n > 0 {
							gc.MaxEvidenceChars = n
						}
						if ref := strVal(gm["reference"]); ref != "" {
							gc.Reference = ref
						}
						if rawTerms, ok := gm["required_terms"].([]any); ok {
							for _, item := range rawTerms {
								if s := strVal(item); s != "" {
									gc.RequiredTerms = append(gc.RequiredTerms, s)
								}
							}
						}
						if rawTools, ok := gm["include_tool_results"].([]any); ok {
							for _, item := range rawTools {
								if s := strVal(item); s != "" {
									gc.IncludeToolResults = append(gc.IncludeToolResults, s)
								}
							}
						}
					}
					out.Groundedness = gc
				}
				if arr, ok := ev["rules"].([]any); ok {
					for _, raw := range arr {
						r, ok := raw.(map[string]any)
						if !ok {
							continue
						}
						rule := DeterministicRule{
							Type: strVal(r["type"]), Pattern: strVal(r["pattern"]),
							Artifact: strVal(r["artifact"]), Schema: strVal(r["schema"]),
							PassLabel: strVal(r["pass_label"]), FailLabel: strVal(r["fail_label"]),
							Reason: strVal(r["reason"]),
						}
						if ec, ok := floatVal(r["exit_code"]); ok {
							v := int(ec)
							rule.ExitCode = &v
						}
						if ma, ok := floatVal(r["max_added_lines"]); ok {
							v := int(ma)
							rule.MaxAddedLines = &v
						}
						out.Rules = append(out.Rules, rule)
					}
				}
			}
		}
	}
	return out
}

func compileSuite(slug string, s definition.BenchmarkSuite, byPath map[string]string, def *CompiledDefinition) *CompiledSuite {
	suiteID, _ := NewID("bench_")
	out := &CompiledSuite{
		ID: suiteID, Slug: slug, Name: s.Name, Description: s.Description,
		CorrectnessScorer: s.CorrectnessScorer, TaskBySlug: make(map[string]CompiledTask),
		MaxParallel: DefaultMaxParallel, BenchmarkBudgetUSD: DefaultBenchmarkBudgetUSD,
	}
	switch {
	case s.ScopeMode != "":
		out.TargetKind = TargetTask
	case s.Worker != "":
		out.TargetKind, out.TargetRef = TargetWorker, s.Worker
	case s.Stage != "":
		out.TargetKind, out.TargetRef = TargetStage, s.Stage
	}
	cfgData := make([]any, 0, len(s.Configurations))
	for _, c := range s.Configurations {
		bc := BenchConfig{Name: c.Name, Workers: c.Workers, XAegis: c.XAegis}
		bc.Runner = strVal(c.XAegis["runner"])
		bc.Branch = strVal(c.XAegis["branch"])
		out.Configurations = append(out.Configurations, bc)
		cfgData = append(cfgData, map[string]any{"name": c.Name, "runner": bc.Runner, "branch": bc.Branch})
	}
	for pos, taskSlug := range s.Tasks {
		t, ok := s.TaskDefs[taskSlug]
		if !ok {
			continue
		}
		ct := CompiledTask{
			Slug: taskSlug, Title: t.Title, Prompt: t.Prompt, SuccessCriteria: t.SuccessCriteria,
			Tags: t.Tags, StartingRepoRefs: t.StartingRepoRefs, HiddenTests: definition.ParseHiddenTests(t.XAegis),
			Harness: ParseTaskEvalHarness(t.XAegis), Position: pos,
			SHA256: sha256Hex(byPath[t.Path]),
		}
		out.Tasks = append(out.Tasks, ct)
		out.TaskBySlug[taskSlug] = ct
	}
	if ev := mapVal(def.FactoryXAegis["evaluation"]); len(ev) > 0 {
		if n, ok := intVal(ev["maxParallel"]); ok && n > 0 {
			out.MaxParallel = n
		}
		if n, ok := floatVal(ev["benchmarkBudgetUsd"]); ok && n > 0 {
			out.BenchmarkBudgetUSD = n
		}
		if pc := mapVal(ev["practiceClone"]); len(pc) > 0 {
			out.PracticeClone = PracticeCloneSpec{
				Enabled: boolVal(pc["enabled"]), TemplateDB: strVal(pc["templateDb"]),
			}
		}
	}
	// Suite sha256 is canonical over suite.yaml + ordered task files.
	h := sha256Hex(byPath[s.Path])
	for _, t := range out.Tasks {
		h = sha256Hex(h + "|" + t.SHA256)
	}
	out.SHA256 = h
	out.Manifest = map[string]any{
		"configurations": cfgData, "tasks": s.Tasks,
		"correctnessScorer": s.CorrectnessScorer, "task_count": len(out.Tasks),
	}
	return out
}

// LoadJudgeRoutes parses AEGIS_EVAL_JUDGE_ROUTES (JSON map name -> JudgeRoute).
func LoadJudgeRoutes(env []string) map[string]JudgeRoute {
	out := make(map[string]JudgeRoute)
	for _, kv := range env {
		if !strings.HasPrefix(kv, "AEGIS_EVAL_JUDGE_ROUTES=") {
			continue
		}
		var routes map[string]JudgeRoute
		if json.Unmarshal([]byte(strings.TrimPrefix(kv, "AEGIS_EVAL_JUDGE_ROUTES=")), &routes) == nil {
			for name, r := range routes {
				out[name] = r
			}
		}
	}
	return out
}

func envValue(env []string, key string) string {
	prefix := key + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			return strings.TrimPrefix(kv, prefix)
		}
	}
	return ""
}

// ValidateJudgeRouteURL enforces HTTPS-only judge routes, blocks userinfo and
// metadata/link-local targets, and requires an explicit dev flag for loopback (F18-F4).
func ValidateJudgeRouteURL(rawURL string, env []string) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return errors.New("judge route base_url is empty")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		// DF-17 / R38: never echo raw URL or query string inside parse errors.
		return errors.New("invalid judge route URL")
	}
	if u.User != nil {
		return errors.New("judge route URL must not contain userinfo")
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return errors.New("judge route URL missing host")
	}
	allowLoopback := strings.EqualFold(envValue(env, "AEGIS_EVAL_ALLOW_LOOPBACK_JUDGE"), "true") ||
		envValue(env, "AEGIS_EVAL_ALLOW_LOOPBACK_JUDGE") == "1"
	isLoopback := host == "localhost"
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() {
			isLoopback = true
		}
		if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
			return errors.New("judge route URL targets disallowed link-local or unspecified IP")
		}
	}
	if host == "metadata.google.internal" || host == "169.254.169.254" {
		return errors.New("judge route URL targets disallowed metadata host")
	}
	if isLoopback {
		if !allowLoopback {
			return errors.New("judge route loopback URL requires AEGIS_EVAL_ALLOW_LOOPBACK_JUDGE=true")
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			return errors.New("judge route URL scheme must be http or https for loopback")
		}
	} else if u.Scheme != "https" {
		return errors.New("judge route URL must use https")
	}
	if allowRaw := strings.TrimSpace(envValue(env, "AEGIS_EVAL_JUDGE_HOST_ALLOWLIST")); allowRaw != "" {
		allowed := false
		for _, entry := range strings.Split(allowRaw, ",") {
			pat := strings.ToLower(strings.TrimSpace(entry))
			if pat == "" {
				continue
			}
			if strings.HasPrefix(pat, "*.") {
				if strings.HasSuffix(host, pat[1:]) && host != pat[2:] {
					allowed = true
					break
				}
			} else if host == pat {
				allowed = true
				break
			}
		}
		if !allowed {
			return fmt.Errorf("judge route host %q is not in AEGIS_EVAL_JUDGE_HOST_ALLOWLIST", host)
		}
	}
	return nil
}

// ValidateJudgeAPIKeyEnv enforces a prefix allowlist for api_key_env so judge
// configs cannot read arbitrary host env vars like PATH or AEGIS_PG_DSN (F18-F4).
func ValidateJudgeAPIKeyEnv(name string, env []string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	upper := strings.ToUpper(name)
	for _, blocked := range []string{"PATH", "HOME", "USER", "PWD", "SHELL", "LD_PRELOAD"} {
		if upper == blocked {
			return fmt.Errorf("judge api_key_env %q is forbidden", name)
		}
	}
	for _, suffix := range []string{"_DSN", "_DATABASE_URL", "_PG_URL"} {
		if strings.HasSuffix(upper, suffix) {
			return fmt.Errorf("judge api_key_env %q is forbidden", name)
		}
	}
	prefixRaw := strings.TrimSpace(envValue(env, "AEGIS_EVAL_API_KEY_ENV_PREFIXES"))
	if prefixRaw == "" {
		prefixRaw = "AEGIS_,ANTHROPIC_,OPENAI_,GEMINI_,GOOGLE_,DEEPSEEK_,AZURE_OPENAI_,EVAL_JUDGE_"
	}
	for _, p := range strings.Split(prefixRaw, ",") {
		p = strings.TrimSpace(p)
		if p != "" && strings.HasPrefix(name, p) {
			return nil
		}
	}
	return fmt.Errorf("judge api_key_env %q does not match allowed prefixes", name)
}

func isSovereignOrZDR(def *CompiledDefinition, env []string) bool {
	mode := strings.ToLower(strings.TrimSpace(envValue(env, "AEGIS_WORKSPACE_MODE")))
	if mode == "sovereign" || mode == "zdr" {
		return true
	}
	if def != nil && def.FactoryXAegis != nil {
		for _, k := range []string{"dataResidency", "residency", "workspaceMode"} {
			v := strings.ToLower(strings.TrimSpace(strVal(def.FactoryXAegis[k])))
			if v == "sovereign" || v == "zdr" {
				return true
			}
		}
	}
	return false
}

// ResolveJudge implements §4.2 precedence:
// (1) scorer.x-aegis.judge; (2) factory.x-aegis.judgeDefaults;
// (3) scorer.model/scorerDefaults.model + AEGIS_EVAL_JUDGE_DEFAULT_ROUTE + provider of route;
// (4) route declared model matching the standard model.
// Provider mismatch with the selected route yields judge_provider_route_mismatch.
func ResolveJudge(sc *CompiledScorer, def *CompiledDefinition, env []string) (JudgeSpec, bool, string) {
	routes := LoadJudgeRoutes(env)
	defaultRoute := envValue(env, "AEGIS_EVAL_JUDGE_DEFAULT_ROUTE")
	factoryJudge := judgeDeclFromXAegis(def.FactoryXAegis, "judgeDefaults")

	decl := JudgeDecl{}
	if sc.Judge != nil {
		decl = *sc.Judge
	} else if factoryJudge.Provider != "" || factoryJudge.Model != "" || factoryJudge.Route != "" {
		decl = factoryJudge
	} else {
		model := sc.Model
		if model == "" && def.ScorerDefaults != nil {
			model = def.ScorerDefaults.Model
		}
		if model != "" {
			decl.Model = model
			decl.Route = defaultRoute
		}
	}
	if decl.Route == "" {
		decl.Route = defaultRoute
	}
	route, ok := routes[decl.Route]
	if !ok {
		return JudgeSpec{}, false, ErrCodeJudgeRouteUnavailable
	}
	if decl.Provider != "" && route.Provider != "" && decl.Provider != route.Provider {
		return JudgeSpec{}, false, ErrCodeJudgeProviderMismatch
	}
	if err := ValidateJudgeRouteURL(route.BaseURL, env); err != nil {
		return JudgeSpec{}, false, ErrCodeJudgeRouteUnavailable
	}
	if err := ValidateJudgeAPIKeyEnv(route.APIKeyEnv, env); err != nil {
		return JudgeSpec{}, false, ErrCodeJudgeRouteUnavailable
	}
	if isSovereignOrZDR(def, env) && !strings.EqualFold(strings.TrimSpace(route.Residency), "local") {
		return JudgeSpec{}, false, ErrCodeJudgeRouteUnavailable
	}
	if decl.Provider == "" {
		decl.Provider = route.Provider
	}
	if decl.Model == "" {
		decl.Model = route.Model
	}
	if decl.Model == "" {
		return JudgeSpec{}, false, ErrCodeJudgeUnresolved
	}
	timeout := time.Duration(route.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	spec := JudgeSpec{
		JudgeDecl: decl, BaseURL: route.BaseURL, APIKeyEnv: route.APIKeyEnv,
		Residency: route.Residency,
		Timeout:   timeout, MaxOutputTokens: route.MaxOutputTokens,
		InputUSDPerMTok: route.InputUSDPerMTok, OutputUSDPerMTok: route.OutputUSDPerMTok,
	}
	return spec, true, ""
}

func resolveScorerJudge(sc *CompiledScorer, def *CompiledDefinition, env []string) {
	if sc.Evaluator == "deterministic" {
		// Deterministic evaluator needs no LLM route (B6: 0 token, 0 cost).
		sc.Enabled = true
		sc.JudgeResolved = true
		return
	}
	spec, ok, code := ResolveJudge(sc, def, env)
	sc.ResolvedJudge = spec
	sc.JudgeResolved = ok
	sc.Enabled = ok
	if !ok {
		sc.JudgeError = code
	}
}

func judgeDeclFromXAegis(xa map[string]any, key string) JudgeDecl {
	m := mapVal(xa[key])
	return JudgeDecl{Provider: strVal(m["provider"]), Model: strVal(m["model"]), Route: strVal(m["route"])}
}

// ResolveBudgetUSD implements the D4/L13 judge budget chain and always returns
// a positive default (0.50 USD) so SetLimit is guaranteed before any judge call.
func ResolveBudgetUSD(sc *CompiledScorer, def *CompiledDefinition, env []string) (float64, bool) {
	if sc != nil && sc.BudgetMaxUSD != nil {
		return *sc.BudgetMaxUSD, true
	}
	if b := mapVal(def.FactoryXAegis["scorerBudget"]); len(b) > 0 {
		if n, ok := floatVal(b["maxUsdPerTask"]); ok {
			return n, true
		}
	}
	if ev := mapVal(def.FactoryXAegis["evaluation"]); len(ev) > 0 {
		if n, ok := floatVal(ev["scorerBudgetUsd"]); ok {
			return n, true
		}
	}
	if raw := envValue(env, "AEGIS_SCORER_BUDGET_USD"); raw != "" {
		if n, err := strconv.ParseFloat(raw, 64); err == nil && n >= 0 {
			return n, true
		}
	}
	return DefaultScorerBudgetUSD, false // false = W0305_SCORER_BUDGET_DEFAULTED
}

// ValidateRepoRefs enforces exact 40-hex commit SHA pinning on startingRepoRefs (§4.4, E0514).
func ValidateRepoRefs(refs []any) bool {
	for _, ref := range refs {
		switch r := ref.(type) {
		case string:
			at := strings.LastIndex(r, "@")
			if at < 0 || !sha40Re.MatchString(r[at+1:]) {
				return false
			}
		case map[string]any:
			if !sha40Re.MatchString(strVal(r["ref"])) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// RepoRefSHA extracts the pinned 40-hex SHA from a startingRepoRefs entry.
func RepoRefSHA(ref any) string {
	switch r := ref.(type) {
	case string:
		at := strings.LastIndex(r, "@")
		if at >= 0 && sha40Re.MatchString(r[at+1:]) {
			return strings.ToLower(r[at+1:])
		}
	case map[string]any:
		if s := strVal(r["ref"]); sha40Re.MatchString(s) {
			return strings.ToLower(s)
		}
	}
	return ""
}

func mapVal(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func strVal(v any) string {
	s, _ := v.(string)
	return s
}

func floatVal(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, !math.IsNaN(n) && !math.IsInf(n, 0)
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func intVal(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), math.Trunc(n) == n
	case string:
		i, err := strconv.Atoi(n)
		return i, err == nil
	default:
		return 0, false
	}
}

func boolVal(v any) bool {
	b, _ := v.(bool)
	return b
}

// SortedSlugs returns deterministic sorted keys of a scorer/suite map.
func SortedSlugs[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
