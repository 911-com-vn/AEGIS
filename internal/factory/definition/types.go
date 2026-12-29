package definition

import (
	"context"
	"time"

	"gopkg.in/yaml.v3"
)

// ValidatorVersion is recorded on every Snapshot and Result produced by this package.
const ValidatorVersion = "f15.1"

// SupportedSchemaVersion is the pinned Open Factory Spec version.
const SupportedSchemaVersion = "0.2.0"

// Default loader and validator limits (F15 §5).
const (
	DefaultMaxErrors    = 100
	DefaultMaxFileBytes = 1 << 20 // 1 MiB
	DefaultMaxTreeBytes = 8 << 20 // 8 MiB
	DefaultMaxYAMLDepth = 20
	DefaultMaxAliases   = 64
)

// File represents a single canonical file in a factory definition tree.
type File struct {
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	MediaType string `json:"media_type"`
	Content   string `json:"content"`
}

// Options configures validation limits and workspace verification.
type Options struct {
	WorkspaceID  string
	MaxErrors    int
	MaxFileBytes int
	MaxTreeBytes int
	MaxYAMLDepth int
	MaxAliases   int
	// Stored is set for a definition that was accepted before. Rules that came
	// later do not apply: work that uses it must go on.
	Stored bool
}

func (o Options) withDefaults() Options {
	if o.MaxErrors <= 0 {
		o.MaxErrors = DefaultMaxErrors
	}
	if o.MaxFileBytes <= 0 {
		o.MaxFileBytes = DefaultMaxFileBytes
	}
	if o.MaxTreeBytes <= 0 {
		o.MaxTreeBytes = DefaultMaxTreeBytes
	}
	if o.MaxYAMLDepth <= 0 {
		o.MaxYAMLDepth = DefaultMaxYAMLDepth
	}
	if o.MaxAliases <= 0 {
		o.MaxAliases = DefaultMaxAliases
	}
	return o
}

// Result is the output of Validate, matching the API ValidationReport shape.
type Result struct {
	OK               bool         `json:"ok"`
	SHA256           string       `json:"sha256,omitempty"`
	SchemaVersion    string       `json:"schema_version"`
	ValidatorVersion string       `json:"validator_version"`
	Summary          Summary      `json:"summary,omitempty"`
	Diagnostics      []Diagnostic `json:"diagnostics"`
	Truncated        bool         `json:"truncated"`
}

// Summary is a deterministic index of declared values in a factory definition.
type Summary struct {
	Name            string            `json:"name"`
	SchemaVersion   string            `json:"schemaVersion"`
	Workers         []WorkerSummary   `json:"workers"`
	Blueprint       *BlueprintSummary `json:"blueprint"`
	Scorers         []string          `json:"scorers"`
	Automations     []string          `json:"automations"`
	Runners         []string          `json:"runners"`
	BenchmarkSuites []string          `json:"benchmarkSuites"`
	Webhooks        []string          `json:"webhooks"`
	Routers         []string          `json:"routers"`
}

// WorkerSummary captures declared fields of a worker (not effective post-inheritance config).
type WorkerSummary struct {
	Name    string   `json:"name"`
	Role    string   `json:"role"`
	Runner  string   `json:"runner,omitempty"`
	Engine  string   `json:"engine,omitempty"`
	Profile string   `json:"profile,omitempty"`
	Model   string   `json:"model,omitempty"`
	Skills  []string `json:"skills"`
}

// BlueprintSummary captures top-level declared blueprint structure.
type BlueprintSummary struct {
	Worker string   `json:"worker"`
	Start  []string `json:"start"`
	Stages []string `json:"stages"`
}

// Snapshot is an immutable persisted factory definition revision.
type Snapshot struct {
	ID            string    `json:"id"`
	FactoryID     string    `json:"factory_id"`
	WorkspaceID   string    `json:"workspace_id"`
	Seq           int64     `json:"seq"`
	SHA256        string    `json:"sha256"`
	SchemaVersion string    `json:"schema_version"`
	Origin        string    `json:"origin"`
	GitCommit     string    `json:"git_commit,omitempty"`
	GitRef        string    `json:"git_ref,omitempty"`
	ParentID      string    `json:"parent_definition_id,omitempty"`
	AppliedBy        string    `json:"applied_by"`
	AppliedAt        time.Time `json:"applied_at"`
	ValidatorVersion string    `json:"validator_version,omitempty"`
	Message          string    `json:"message,omitempty"`
	Files            []File    `json:"files"`
	Summary       Summary   `json:"summary"`
}

// Store is the narrow read interface consumed by downstream phases (F16+).
type Store interface {
	Snapshot(ctx context.Context, fdefID string) (Snapshot, error)
	ActiveDefinition(ctx context.Context, factoryID string) (Snapshot, error)
}

// parsedDoc holds parsed YAML metadata for line/column mapping and schema validation.
type parsedDoc struct {
	Path       string
	Node       *yaml.Node // document mapping node (root value, unwrapped from yaml.DocumentNode)
	Data       any        // generic Go map/slice/scalar suitable for JSON Schema validation
	Body       string     // markdown body (for frontmatter files)
	BodyOffset int        // 1-based line number where markdown body starts
	LineOffset int        // 0 for YAML files, 1 for frontmatter files (offset of line 1 in YAML block)
	HasFM      bool       // whether file had YAML frontmatter
	RawContent string
}

// Tree holds the loaded and parsed factory definition tree.
type Tree struct {
	Files           []File
	Factory         FactoryFile
	Workers         map[string]Worker
	Automations     map[string]Automation
	Runners         map[string]Runner
	Webhooks        map[string]Webhook
	Scorers         map[string]Scorer
	BenchmarkSuites map[string]BenchmarkSuite
	Imports         map[string]ImportFile
	Routers         map[string]RouterFile
	SelfImprovement *SelfImprovementAgent
	StagePrompts    map[string]string // path -> normalized LF content
	SkillFiles      []string          // paths under skills/ and workers/<name>/skills/
	HasAgentsRoot   bool
	HasWorkersRoot  bool
	HasXAegis       bool

	// Internal parsed documents for L2/L3/L4 validation with line/col lookup.
	factoryDoc         *parsedDoc
	workerDocs         map[string]*parsedDoc
	automationDocs     map[string]*parsedDoc
	runnerDocs         map[string]*parsedDoc
	webhookDocs        map[string]*parsedDoc
	scorerDocs         map[string]*parsedDoc
	benchmarkSuiteDocs map[string]*parsedDoc
	benchmarkTaskDocs  map[string]*parsedDoc // key: suite/task
	importDocs         map[string]*parsedDoc
	routerDocs         map[string]*parsedDoc
	selfImpDoc         *parsedDoc
	filesByPath        map[string]File
	gatedExtPaths      []string // extension files present while factory.yaml lacks x-aegis
}

// FactoryFile represents the top-level factory.yaml document.
type FactoryFile struct {
	SchemaVersion  string                    `yaml:"schemaVersion" json:"schemaVersion"`
	Name           string                    `yaml:"name" json:"name"`
	Description    *string                   `yaml:"description" json:"description,omitempty"`
	CodeForges     []string                  `yaml:"codeForges" json:"codeForges,omitempty"`
	Repositories   []Repository              `yaml:"repositories" json:"repositories"`
	Secrets        []string                  `yaml:"secrets" json:"secrets,omitempty"`
	MCPServers     map[string]MCPServerEntry `yaml:"mcpServers" json:"mcpServers,omitempty"`
	Hooks          []HookSource              `yaml:"hooks" json:"hooks,omitempty"`
	NetworkPolicy  *NetworkPolicy            `yaml:"networkPolicy" json:"networkPolicy,omitempty"`
	CloudProviders map[string]any            `yaml:"cloudProviders" json:"cloudProviders,omitempty"`
	Integrations   []Integration             `yaml:"integrations" json:"integrations,omitempty"`
	Extends        any                       `yaml:"extends" json:"extends,omitempty"`
	WorkerDefaults *WorkerDefaults           `yaml:"workerDefaults" json:"workerDefaults,omitempty"`
	AgentDefaults  *WorkerDefaults           `yaml:"agentDefaults" json:"agentDefaults,omitempty"`
	ScorerDefaults *ScorerDefaults           `yaml:"scorerDefaults" json:"scorerDefaults,omitempty"`
	Blueprint      *Blueprint                `yaml:"blueprint" json:"blueprint,omitempty"`
	XAegis         map[string]any            `yaml:"x-aegis" json:"x-aegis,omitempty"`
}

// Repository declares a repository in the factory's scope.
type Repository struct {
	Owner     string `yaml:"owner" json:"owner"`
	Name      string `yaml:"name" json:"name"`
	CodeForge string `yaml:"codeForge" json:"codeForge,omitempty"`
	Deferred  bool   `yaml:"deferred" json:"deferred,omitempty"`
}

// RepoRef references a repository in requiredRepos (OFS v0.2.0).
type RepoRef struct {
	Owner     string `yaml:"owner" json:"owner"`
	Name      string `yaml:"name" json:"name"`
	CodeForge string `yaml:"codeForge" json:"codeForge,omitempty"`
}

// MCPServerEntry describes a stdio or HTTP MCP server configuration.
type MCPServerEntry struct {
	Command string            `yaml:"command" json:"command,omitempty"`
	Args    []string          `yaml:"args" json:"args,omitempty"`
	Env     map[string]string `yaml:"env" json:"env,omitempty"`
	URL     string            `yaml:"url" json:"url,omitempty"`
	Headers map[string]string `yaml:"headers" json:"headers,omitempty"`
}

// HookSource describes a hook source entry.
type HookSource struct {
	Format     string `yaml:"format" json:"format"`
	Path       string `yaml:"path" json:"path"`
	Repository string `yaml:"repository" json:"repository,omitempty"`
	Strict     bool   `yaml:"strict" json:"strict,omitempty"`
}

// NetworkPolicy controls outbound egress hosts.
type NetworkPolicy struct {
	AllowedHosts []string `yaml:"allowedHosts" json:"allowedHosts,omitempty"`
	DeniedHosts  []string `yaml:"deniedHosts" json:"deniedHosts,omitempty"`
}

// Integration declares an external integration provider attached to the factory.
type Integration struct {
	Type string `yaml:"type" json:"type"`
}

// WorkerDefaults provides execution defaults inherited by workers and automations.
type WorkerDefaults struct {
	Model      string                    `yaml:"model" json:"model,omitempty"`
	Harness    *HarnessConfig            `yaml:"harness" json:"harness,omitempty"`
	Runner     string                    `yaml:"runner" json:"runner,omitempty"`
	Secrets    []string                  `yaml:"secrets" json:"secrets,omitempty"`
	MCPServers map[string]MCPServerEntry `yaml:"mcpServers" json:"mcpServers,omitempty"`
	Hooks      []HookSource              `yaml:"hooks" json:"hooks,omitempty"`
	XAegis     map[string]any            `yaml:"x-aegis" json:"x-aegis,omitempty"`
}

// ScorerDefaults provides execution defaults inherited by scorers.
type ScorerDefaults struct {
	Model      string                    `yaml:"model" json:"model,omitempty"`
	Runner     string                    `yaml:"runner" json:"runner,omitempty"`
	Secrets    []string                  `yaml:"secrets" json:"secrets,omitempty"`
	MCPServers map[string]MCPServerEntry `yaml:"mcpServers" json:"mcpServers,omitempty"`
}

// HarnessConfig represents a worker/automation harness configuration.
type HarnessConfig struct {
	Type           string `yaml:"type" json:"type"`
	Model          string `yaml:"model" json:"model"`
	ReasoningLevel string `yaml:"reasoningLevel" json:"reasoningLevel,omitempty"`
	Auth           any    `yaml:"auth" json:"auth,omitempty"`
}

// Blueprint defines the factory workflow graph.
type Blueprint struct {
	Extends       any                       `yaml:"extends" json:"extends,omitempty"`
	Params        map[string]any            `yaml:"params" json:"params,omitempty"`
	Staffing      map[string]string         `yaml:"staffing" json:"staffing,omitempty"`
	Workers       map[string]string         `yaml:"workers" json:"workers,omitempty"`
	GateOverrides map[string]any            `yaml:"gateOverrides" json:"gateOverrides,omitempty"`
	Worker        string                    `yaml:"worker" json:"worker,omitempty"`
	Start         *BlueprintStart           `yaml:"start" json:"start,omitempty"`
	Stages        map[string]BlueprintStage `yaml:"stages" json:"stages,omitempty"`
}

// BlueprintStart holds entry transitions for a blueprint scope.
type BlueprintStart struct {
	To BlueprintEdges `yaml:"to" json:"to"`
}

// BlueprintEdge represents one conditional transition edge.
type BlueprintEdge struct {
	Stage  string         `yaml:"stage" json:"stage"`
	When   string         `yaml:"when" json:"when"`
	XAegis map[string]any `yaml:"x-aegis" json:"x-aegis,omitempty"`
}

// BlueprintEdges holds either a single unconditional target or ordered conditional edges.
type BlueprintEdges struct {
	Single      string
	Conditional []BlueprintEdge
}

// Targets returns all target stage names referenced by these edges in order.
func (e BlueprintEdges) Targets() []string {
	if e.Single != "" {
		return []string{e.Single}
	}
	out := make([]string, 0, len(e.Conditional))
	for _, c := range e.Conditional {
		out = append(out, c.Stage)
	}
	return out
}

// BlueprintGate defines a human-in-the-loop pause point.
type BlueprintGate struct {
	When    string         `yaml:"when" json:"when,omitempty"`
	Prompt  string         `yaml:"prompt" json:"prompt"`
	Outputs string         `yaml:"outputs" json:"outputs"`
	XAegis  map[string]any `yaml:"x-aegis" json:"x-aegis,omitempty"`
}

// BlueprintPrompt represents either inline text or a file reference.
type BlueprintPrompt struct {
	Inline string
	File   string
}

// BlueprintStage defines a leaf stage, inline nested scope, or imported scope.
type BlueprintStage struct {
	DisplayName   *string                   `yaml:"displayName" json:"displayName,omitempty"`
	Description   *string                   `yaml:"description" json:"description,omitempty"`
	Worker        string                    `yaml:"worker" json:"worker,omitempty"`
	Extends       any                       `yaml:"extends" json:"extends,omitempty"`
	Params        map[string]any            `yaml:"params" json:"params,omitempty"`
	Staffing      map[string]string         `yaml:"staffing" json:"staffing,omitempty"`
	Workers       map[string]string         `yaml:"workers" json:"workers,omitempty"`
	GateOverrides map[string]any            `yaml:"gateOverrides" json:"gateOverrides,omitempty"`
	Inputs        string                    `yaml:"inputs" json:"inputs,omitempty"`
	Outputs       string                    `yaml:"outputs" json:"outputs,omitempty"`
	Prompt        *BlueprintPrompt          `yaml:"prompt" json:"prompt,omitempty"`
	Gates         map[string]BlueprintGate  `yaml:"gates" json:"gates,omitempty"`
	To            BlueprintEdges            `yaml:"to" json:"to"`
	Start         *BlueprintStart           `yaml:"start" json:"start,omitempty"`
	Stages        map[string]BlueprintStage `yaml:"stages" json:"stages,omitempty"`
	XAegis        map[string]any            `yaml:"x-aegis" json:"x-aegis,omitempty"`
}

// Worker represents workers/<name>/worker.md (or normalized agents/<name>/agent.md).
type Worker struct {
	Name          string
	Path          string
	Extends       any
	Params        map[string]any
	Description   string
	WorkerRole    string // omitted/null => "custom"
	SpawnableBy   []string
	HasSpawnable  bool
	Model         string
	Harness       *HarnessConfig
	Runner        string
	Secrets       []string
	MCPServers    map[string]MCPServerEntry
	RequiredRepos []RepoRef
	Hooks         []HookSource
	NetworkPolicy *NetworkPolicy
	XAegis        map[string]any
	Body          string
	Skills        []string
}

// Automation represents automations/<name>/automation.md.
type Automation struct {
	Name          string
	Path          string
	Extends       any
	DisplayName   string
	Enabled       *bool
	Worker        string
	Stage         string
	Model         string
	Harness       *HarnessConfig
	Runner        string
	Secrets       []string
	MCPServers    map[string]MCPServerEntry
	RequiredRepos []RepoRef
	Triggers      []AutomationTrigger
	XAegis        map[string]any
	Body          string
}

// AutomationTrigger represents one trigger entry in automation.md.
type AutomationTrigger struct {
	Provider string         `yaml:"provider" json:"provider"`
	Event    string         `yaml:"event" json:"event"`
	Filter   map[string]any `yaml:"filter" json:"filter,omitempty"`
	Schedule *InlineSched   `yaml:"schedule" json:"schedule,omitempty"`
}

// InlineSched represents an inline cron schedule on a trigger.
type InlineSched struct {
	Name string `yaml:"name" json:"name,omitempty"`
	Cron string `yaml:"cron" json:"cron"`
}

// Runner represents runners/<name>.yaml.
type Runner struct {
	Name          string
	Path          string
	Extends       any
	Description   string
	SetupCommands []string
	InstanceShape map[string]any
	Capabilities  map[string]any
	Platform      map[string]any
}

// Webhook represents webhooks/<name>.yaml.
type Webhook struct {
	Name             string
	Path             string
	AuthMode         string
	SignatureScheme  string
	SecretName       string
	DeliveryIDHeader string
	Enabled          *bool
}

// ScorerLabel defines one classification label of a scorer.
type ScorerLabel struct {
	Value       string
	Score       float64
	Description string
}

// Scorer represents scorers/<slug>/scorer.md.
type Scorer struct {
	Slug         string
	Path         string
	Extends      any
	Name         string
	Description  string
	Workers      []string
	Stages       []string
	ScopeMode    string
	Output       string
	Labels       []ScorerLabel
	PassingScore *float64
	SamplingRate *float64
	Model        string
	Runner       string
	Secrets      []string
	MCPServers   map[string]MCPServerEntry
	XAegis       map[string]any
	Body         string
}

// BenchmarkSuite represents benchmarks/<suite>/suite.yaml.
type BenchmarkSuite struct {
	Slug              string
	Path              string
	Name              string
	Description       string
	Worker            string
	Stage             string
	ScopeMode         string
	CorrectnessScorer *CorrectnessScorer
	Configurations    []BenchmarkConfig
	Tasks             []string
	TaskDefs          map[string]BenchmarkTask
}

// CorrectnessScorer holds optional overrides for the built-in correctness scorer.
type CorrectnessScorer struct {
	Runner string
	Model  string
}

// BenchmarkConfig holds one matrix configuration variant in suite.yaml.
type BenchmarkConfig struct {
	Name    string
	Workers []BenchmarkWorkerOverride
	XAegis  map[string]any
}

// BenchmarkWorkerOverride overrides a worker's model or harness in a benchmark config.
type BenchmarkWorkerOverride struct {
	Worker  string
	Model   string
	Harness *HarnessConfig
	XAegis  map[string]any
}

// BenchmarkTask represents benchmarks/<suite>/tasks/<task>.yaml.
type BenchmarkTask struct {
	Slug             string
	Path             string
	Title            string
	Prompt           string
	SuccessCriteria  string
	Tags             []string
	StartingRepoRefs []any
	XAegis           map[string]any
}

// ImportFile represents imports/<alias>.yaml.
type ImportFile struct {
	Alias string
	Path  string
	Raw   map[string]any
}

// RouterFile represents routers/<slug>.yaml (AEGIS extension).
type RouterFile struct {
	Slug   string
	Path   string
	XAegis map[string]any
}

// SelfImprovementAgent represents self-improvement/agent.md (AEGIS extension).
type SelfImprovementAgent struct {
	Path   string
	XAegis map[string]any
	Body   string
}
