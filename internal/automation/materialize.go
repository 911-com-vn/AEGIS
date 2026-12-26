// Package automation - F19 materialization of Open Factory Spec v0.2.0
// automations/<name>/automation.md into automations rows (spec §2.1, D19.4).
package automation

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/integration"
	"gopkg.in/yaml.v3"
)

var (
	ErrStageWorkerXOR   = errors.New("stage_worker_xor")
	ErrScheduleRequired = errors.New("schedule_required")
	ErrInvalidAutomation = errors.New("invalid_automation")
	ErrInvalidWebhook    = errors.New("invalid_webhook")
)

var automationPathRe = regexp.MustCompile(`^automations/([a-z0-9][a-z0-9_-]{0,60})/automation\.md$`)

// AutomationDefinition is the parsed frontmatter + markdown body of
// automations/<name>/automation.md (§2.1).
type AutomationDefinition struct {
	Name          string
	DisplayName   string                         `yaml:"displayName"`
	Enabled       *bool                          `yaml:"enabled"`
	Worker        string                         `yaml:"worker"`
	Stage         string                         `yaml:"stage"`
	Model         string                         `yaml:"model"`
	Harness       map[string]any                 `yaml:"harness"`
	Runner        string                         `yaml:"runner"`
	Secrets       []string                       `yaml:"secrets"`
	MCPServers    map[string]any                 `yaml:"mcpServers"`
	RequiredRepos []any                          `yaml:"requiredRepos"`
	Triggers      []definition.AutomationTrigger `yaml:"triggers"`
	XAegis        map[string]any                 `yaml:"x-aegis"`
	Prompt        string
}

func (d AutomationDefinition) IsEnabled() bool { return d.Enabled == nil || *d.Enabled }

// ParseAutomationDefinition splits YAML frontmatter from the markdown body.
func ParseAutomationDefinition(content string) (AutomationDefinition, error) {
	var d AutomationDefinition
	text := strings.ReplaceAll(content, "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return d, fmt.Errorf("%w: missing YAML frontmatter", ErrInvalidAutomation)
	}
	rest := text[4:]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return d, fmt.Errorf("%w: unterminated YAML frontmatter", ErrInvalidAutomation)
	}
	front := rest[:end]
	d.Prompt = strings.TrimSpace(strings.TrimPrefix(rest[end+len("\n---"):], "\n"))
	if err := yaml.Unmarshal([]byte(front), &d); err != nil {
		return d, fmt.Errorf("%w: frontmatter: %v", ErrInvalidAutomation, err)
	}
	return d, nil
}

// ValidateAutomation enforces F19 semantics (stage XOR worker, event catalogue,
// filter keys, UTC cron). No top-level key is added to the OFS spec.
func ValidateAutomation(d AutomationDefinition) error {
	if d.Name == "" || !automationPathRe.MatchString("automations/" + d.Name + "/automation.md") {
		return fmt.Errorf("%w: invalid automation name %q", ErrInvalidAutomation, d.Name)
	}
	if (d.Stage == "") == (d.Worker == "") {
		return fmt.Errorf("%w: %s must set exactly one of stage or worker", ErrStageWorkerXOR, d.Name)
	}
	if len(d.Triggers) == 0 {
		return fmt.Errorf("%w: %s has no triggers", ErrInvalidAutomation, d.Name)
	}
	for i, t := range d.Triggers {
		if t.Provider == "" || t.Event == "" {
			return fmt.Errorf("%w: %s trigger[%d] missing provider/event", ErrInvalidAutomation, d.Name, i)
		}
		if err := integration.ValidateFilter(t.Provider, t.Event, integration.Filter(t.Filter)); err != nil {
			return fmt.Errorf("%s trigger[%d]: %w", d.Name, i, err)
		}
		if t.Provider == "schedule" && t.Event == "cron_fired" {
			if t.Schedule == nil || t.Schedule.Cron == "" {
				return fmt.Errorf("%w: %s trigger[%d] missing schedule.cron", ErrScheduleRequired, d.Name, i)
			}
			if _, err := ParseCronExpression(t.Schedule.Cron); err != nil {
				return fmt.Errorf("%w: %s trigger[%d] invalid cron %q", ErrInvalidAutomation, d.Name, i, t.Schedule.Cron)
			}
		} else if t.Schedule != nil {
			return fmt.Errorf("%w: %s trigger[%d] schedule only allowed for schedule/cron_fired", ErrInvalidAutomation, d.Name, i)
		}
	}
	return nil
}

// AutomationKey is the materialization upsert key (factory_id, name, trigger_index).
type AutomationKey struct {
	Name         string
	TriggerIndex int
}

// MaterializeStore persists materialized rows inside the definition apply tx.
type MaterializeStore interface {
	UpsertAutomation(ctx context.Context, row FactoryAutomation) error
	// DisableMissing disables existing factory rows whose key is absent from
	// keep (rows are never deleted, preserving history; D19.4).
	DisableMissing(ctx context.Context, factoryID string, keep []AutomationKey) (int, error)
}

// Materialize parses every automations/<name>/automation.md file in a definition
// snapshot, validates semantics, upserts one row per trigger and disables rows
// that disappeared from the snapshot.
func Materialize(ctx context.Context, store MaterializeStore, factoryID, snapshotID string, files []definition.File) (int, error) {
	return materializeWithMeta(ctx, store, factoryID, snapshotID, "", "", files)
}

func materializeWithMeta(ctx context.Context, store MaterializeStore, factoryID, snapshotID, workspaceID, createdBy string, files []definition.File) (int, error) {
	if store == nil {
		return 0, errors.New("materialize: nil store")
	}
	keep := []AutomationKey{}
	rows := []FactoryAutomation{}
	for _, f := range files {
		m := automationPathRe.FindStringSubmatch(f.Path)
		if m == nil {
			continue
		}
		name := m[1]
		def, err := ParseAutomationDefinition(f.Content)
		if err != nil {
			return 0, err
		}
		def.Name = name
		if err := ValidateAutomation(def); err != nil {
			return 0, err
		}
		overrides := map[string]any{}
		for key, val := range map[string]any{
			"model": def.Model, "harness": def.Harness, "runner": def.Runner,
			"secrets": def.Secrets, "mcpServers": def.MCPServers,
			"requiredRepos": def.RequiredRepos, "x-aegis": def.XAegis,
		} {
			if val != nil {
				overrides[key] = val
			}
		}
		for i, t := range def.Triggers {
			spec := map[string]any{"provider": t.Provider, "event": t.Event, "trigger_index": i}
			if len(t.Filter) > 0 {
				spec["filter"] = t.Filter
			}
			if t.Schedule != nil {
				spec["schedule"] = map[string]any{"name": t.Schedule.Name, "cron": t.Schedule.Cron}
			}
			row := FactoryAutomation{
				ID:                   fmt.Sprintf("aut_%s_%s_%d", factoryID, name, i),
				Name:                 name,
				DisplayName:          def.DisplayName,
				TriggerIndex:         i,
				FactoryID:            factoryID,
				WorkspaceID:          workspaceID,
				Enabled:              def.IsEnabled(),
				TriggerSpec:          spec,
				TargetWorker:         def.Worker,
				TargetStage:          def.Stage,
				TargetOverrides:      overrides,
				DefinitionSnapshotID: snapshotID,
				Prompt:               def.Prompt,
				CreatedBy:            createdBy,
			}
			row.TriggerSpec["trigger_kind"] = integration.TriggerKindFromSpec(t.Provider, t.Event)
			rows = append(rows, row)
			keep = append(keep, AutomationKey{Name: name, TriggerIndex: i})
		}
	}
	for _, row := range rows {
		if err := store.UpsertAutomation(ctx, row); err != nil {
			return 0, fmt.Errorf("materialize upsert %s trigger %v: %w", row.ID, row.TriggerSpec, err)
		}
	}
	disabled, err := store.DisableMissing(ctx, factoryID, keep)
	if err != nil {
		return 0, err
	}
	_ = disabled
	return len(rows), nil
}

// MaterializeSnapshot is Materialize over a full F15 definition.Snapshot.
func MaterializeSnapshot(ctx context.Context, store MaterializeStore, snap definition.Snapshot) (int, error) {
	createdBy := strings.TrimSpace(snap.AppliedBy)
	if createdBy == "" {
		createdBy = "system:factory"
	}
	return materializeWithMeta(ctx, store, snap.FactoryID, snap.ID, snap.WorkspaceID, createdBy, snap.Files)
}

// ValidateWebhook enforces webhooks/<name>.yaml semantics (§2.2).
func ValidateWebhook(name string, cfg integration.CustomWebhookConfig) error {
	if name == "" || integration.IsValidSourceName(name) == false {
		return fmt.Errorf("%w: invalid webhook name %q", ErrInvalidWebhook, name)
	}
	mode := cfg.AuthMode
	if mode == "" {
		mode = "token"
	}
	switch mode {
	case "token", "url-token":
	case "signature":
		switch cfg.SignatureScheme {
		case integration.SchemeAegisV1, integration.SchemeGitHub,
			integration.SchemeStandardWebhooks, integration.SchemeStripe,
			integration.SchemeSentry, integration.SchemePagerDuty, integration.SchemeVercel:
		default:
			return fmt.Errorf("%w: unsupported signatureScheme %q", ErrInvalidWebhook, cfg.SignatureScheme)
		}
	default:
		return fmt.Errorf("%w: unsupported authMode %q", ErrInvalidWebhook, mode)
	}
	hdr := strings.ToLower(cfg.DeliveryIDHeader)
	if hdr == "authorization" || hdr == "cookie" || hdr == "x-aegis-signature" {
		return fmt.Errorf("%w: credential header %q cannot be deliveryIdHeader", ErrInvalidWebhook, cfg.DeliveryIDHeader)
	}
	if cfg.SecretName == "" {
		return fmt.Errorf("%w: secretName is required", ErrInvalidWebhook)
	}
	return nil
}

// TriggerIndexKey formats a trigger index for logs.
func TriggerIndexKey(i int) string { return strconv.Itoa(i) }

// CronDueNow is a convenience predicate for tests on UTC cron expressions.
func CronDueNow(expr string, now time.Time) (bool, error) {
	sched, err := ParseCronExpression(expr)
	if err != nil {
		return false, err
	}
	prev, next, ok := ScheduledBefore(sched, now.UTC())
	if !ok {
		return false, nil
	}
	_ = next
	return now.UTC().Sub(prev) <= time.Minute, nil
}
