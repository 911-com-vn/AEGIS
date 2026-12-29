package definition

import (
	"fmt"
	"sort"
)

// Diagnostic severity values.
const (
	SeverityError   = "error"
	SeverityWarning = "warning"
)

// Diagnostic codes defined in F15 §5.
const (
	// L0 tree
	ErrFactoryYAMLMissing = "E0101_FACTORY_YAML_MISSING"
	ErrTreePathUnsafe     = "E0102_TREE_PATH_UNSAFE"
	ErrTreeSymlink        = "E0103_TREE_SYMLINK"
	ErrTreeTooLarge       = "E0104_TREE_TOO_LARGE"
	ErrTreeMixedRoots     = "E0105_TREE_MIXED_ROOTS"
	ErrFrontmatterMissing = "E0106_FRONTMATTER_MISSING"
	ErrFileNotUTF8        = "E0107_FILE_NOT_UTF8"

	// L1 syntax
	ErrYAMLSyntax          = "E0201_YAML_SYNTAX"
	ErrYAMLDuplicateKey    = "E0202_YAML_DUPLICATE_KEY"
	ErrFrontmatterUnclosed = "E0203_FRONTMATTER_UNCLOSED"

	// L2 schema
	ErrSchemaUnknownField = "E0301_SCHEMA_UNKNOWN_FIELD"
	ErrSchemaVersion      = "E0302_SCHEMA_VERSION"
	ErrXAegisUnknownKey   = "E0303_XAEGIS_UNKNOWN_KEY"
	ErrExtensionShape     = "E0304_EXTENSION_SHAPE"

	// L3 references
	ErrRefWorkerMissing    = "E0401_REF_WORKER_MISSING"
	ErrRefRunnerMissing    = "E0402_REF_RUNNER_MISSING"
	ErrRefStageMissing     = "E0403_REF_STAGE_MISSING"
	ErrStagePromptFile     = "E0404_STAGE_PROMPT_FILE"
	ErrRefRepoNotDeclared  = "E0405_REF_REPO_NOT_DECLARED"
	ErrRefScorerTarget     = "E0406_REF_SCORER_TARGET"
	ErrBenchmarkTaskSet    = "E0407_BENCHMARK_TASK_SET"
	ErrSpawnableByUnknown  = "E0408_SPAWNABLEBY_UNKNOWN"
	ErrRefRouterMissing    = "E0409_REF_ROUTER_MISSING"
	ErrImportUnresolved    = "E0410_IMPORT_UNRESOLVED"

	// L4 semantic
	ErrForemanCount            = "E0501_FOREMAN_COUNT"
	ErrStageNameDuplicate      = "E0502_STAGE_NAME_DUPLICATE"
	ErrStageEdgeInvalid        = "E0503_STAGE_EDGE_INVALID"
	ErrStageEndUnreachable     = "E0504_STAGE_END_UNREACHABLE"
	ErrScopeContainmentCycle   = "E0505_SCOPE_CONTAINMENT_CYCLE"
	ErrForemanInNestedScope    = "E0506_FOREMAN_IN_NESTED_SCOPE"
	ErrForemanNotRoot          = "E0507_FOREMAN_NOT_ROOT"
	ErrSpawnableByWithBlueprint = "E0508_SPAWNABLEBY_WITH_BLUEPRINT"
	ErrModelHarnessXOR         = "E0509_MODEL_HARNESS_XOR"
	ErrCodeForgeAmbiguous      = "E0510_CODEFORGE_AMBIGUOUS"
	ErrScorerTargetCount       = "E0511_SCORER_TARGET_COUNT"
	ErrScorerLabels            = "E0512_SCORER_LABELS"
	ErrBenchmarkTargetCount    = "E0513_BENCHMARK_TARGET_COUNT"
	ErrBenchmarkRepoSHA        = "E0514_BENCHMARK_REPO_SHA"
	ErrAutomationTarget        = "E0515_AUTOMATION_TARGET"
	ErrScorerBudgetInvalid     = "E0516_SCORER_BUDGET_INVALID"
	ErrBudgetBounds            = "E0517_BUDGET_BOUNDS"
	ErrXAegisWorkspaceMismatch = "E0518_XAEGIS_WORKSPACE_MISMATCH"
	ErrHarnessConflict         = "E0519_HARNESS_CONFLICT"
	ErrEngineOrProfileUnknown  = "E0520_ENGINE_OR_PROFILE_UNKNOWN"
	ErrSelfImprovementMode     = "E0521_SELFIMPROVEMENT_MODE"
	ErrAliasInvalid            = "E0522_ALIAS_INVALID"
	ErrStagePromptMissing      = "E0523_STAGE_PROMPT_MISSING"
	ErrRouterTarget            = "E0524_ROUTER_TARGET"
	ErrSkillInvalid            = "E0525_SKILL_INVALID"
	ErrRouterRuleInvalid       = "E0526_ROUTER_RULE_INVALID"
	ErrHarnessUnsupported      = "E0527_HARNESS_UNSUPPORTED"
	ErrHooksUnsupported        = "E0528_HOOKS_UNSUPPORTED"
	ErrAuthSecretNotForward    = "E0529_AUTH_SECRET_NOT_FORWARDABLE"
	ErrBenchmarkConfigInvalid  = "E0530_BENCHMARK_CONFIG_INVALID"
	ErrBenchmarkBranchOverride = "E0531_BENCHMARK_BRANCH_OVERRIDES"
	ErrScorerRubricMissing     = "E0532_SCORER_RUBRIC_MISSING"

	// Warnings
	WarnUnknownPath           = "W0301_UNKNOWN_PATH"
	WarnStagePromptUnused     = "W0302_STAGE_PROMPT_UNUSED"
	WarnExtensionGated        = "W0303_EXTENSION_GATED"
	WarnSecretLikeContent     = "W0304_SECRET_LIKE_CONTENT"
	WarnScorerBudgetDefaulted  = "W0305_SCORER_BUDGET_DEFAULTED"
	WarnSkillEngineMismatch    = "W0530_SKILL_ENGINE_MISMATCH"
	WarnSkillAllowedTools      = "W0531_SKILL_ALLOWED_TOOLS_IGNORED"
	WarnSkillFieldInvalid      = "W0532_SKILL_FIELD_INVALID"
	WarnBlindReviewNotReadonly = "W0540_BLIND_REVIEW_NOT_READONLY"
)

// Diagnostic reports a single validation error or warning.
type Diagnostic struct {
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Path     string `json:"path"`
	Line     int    `json:"line"`
	Column   int    `json:"column"`
	Pointer  string `json:"pointer,omitempty"`
	Message  string `json:"message"`
}

func (d Diagnostic) String() string {
	return fmt.Sprintf("%s:%d:%d: %s %s: %s", d.Path, d.Line, d.Column, d.Severity, d.Code, d.Message)
}

func newError(code, path string, line, col int, pointer, msg string) Diagnostic {
	if line < 1 {
		line = 1
	}
	if col < 1 {
		col = 1
	}
	return Diagnostic{
		Severity: SeverityError,
		Code:     code,
		Path:     path,
		Line:     line,
		Column:   col,
		Pointer:  pointer,
		Message:  msg,
	}
}

func newWarning(code, path string, line, col int, pointer, msg string) Diagnostic {
	if line < 1 {
		line = 1
	}
	if col < 1 {
		col = 1
	}
	return Diagnostic{
		Severity: SeverityWarning,
		Code:     code,
		Path:     path,
		Line:     line,
		Column:   col,
		Pointer:  pointer,
		Message:  msg,
	}
}

// sortAndCapDiagnostics orders diagnostics deterministically by path -> line -> column -> code
// and caps them at maxErrors, returning truncated=true when items were dropped.
func sortAndCapDiagnostics(diags []Diagnostic, maxErrors int) ([]Diagnostic, bool) {
	if len(diags) == 0 {
		return nil, false
	}
	out := make([]Diagnostic, len(diags))
	copy(out, diags)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		if out[i].Column != out[j].Column {
			return out[i].Column < out[j].Column
		}
		if out[i].Code != out[j].Code {
			return out[i].Code < out[j].Code
		}
		if out[i].Pointer != out[j].Pointer {
			return out[i].Pointer < out[j].Pointer
		}
		return out[i].Message < out[j].Message
	})
	if maxErrors > 0 && len(out) > maxErrors {
		return out[:maxErrors], true
	}
	return out, false
}

func hasErrors(diags []Diagnostic) bool {
	for _, d := range diags {
		if d.Severity == SeverityError {
			return true
		}
	}
	return false
}
