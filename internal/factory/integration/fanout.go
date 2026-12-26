package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/aegis/aegis/internal/factory/workitem"
)

// AutomationRow is one materialized automations row (0020) relevant to F19.
type AutomationRow struct {
	AutomationID         string         `json:"automation_id"`
	FactoryID            string         `json:"factory_id,omitempty"`
	WorkspaceID          string         `json:"workspace_id"`
	Name                 string         `json:"name,omitempty"`
	Enabled              bool           `json:"enabled"`
	TriggerKind          string         `json:"trigger_kind"`
	TriggerSpec          map[string]any `json:"trigger_spec"`
	TargetWorker         string         `json:"target_worker,omitempty"`
	TargetStage          string         `json:"target_stage,omitempty"`
	TargetOverrides      map[string]any `json:"target_overrides,omitempty"`
	DefinitionSnapshotID string         `json:"definition_snapshot_id,omitempty"`
}

// TriggerProvider returns trigger_spec.provider.
func (a AutomationRow) TriggerProvider() string {
	return jsonString(a.TriggerSpec, "provider")
}

// TriggerEvent returns trigger_spec.event.
func (a AutomationRow) TriggerEvent() string {
	return jsonString(a.TriggerSpec, "event")
}

// TriggerFilter returns trigger_spec.filter as a Filter.
func (a AutomationRow) TriggerFilter() Filter {
	m, _ := a.TriggerSpec["filter"].(map[string]any)
	return Filter(m)
}

// AutomationSource lists enabled automations eligible for one inbound event.
type AutomationSource interface {
	ListForEvent(ctx context.Context, workspaceID, source string) ([]AutomationRow, error)
}

// WorkItemCreator is the F16 workitem.Service.Create seam.
type WorkItemCreator interface {
	Create(ctx context.Context, in workitem.CreateInput) (workitem.WorkItem, bool, error)
}

// MemoryAutomationSource is a deterministic in-memory AutomationSource.
type MemoryAutomationSource struct {
	Rows []AutomationRow
}

func (s *MemoryAutomationSource) ListForEvent(_ context.Context, workspaceID, _ string) ([]AutomationRow, error) {
	out := []AutomationRow{}
	for _, a := range s.Rows {
		if a.Enabled && (workspaceID == "" || a.WorkspaceID == workspaceID) {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AutomationID < out[j].AutomationID })
	return out, nil
}

// Processor drives one accepted delivery: normalize -> merge or fan-out -> ledger.
// It never calls any merge API (D19.7 / R21).
type Processor struct {
	Store       DeliveryStore
	Registry    *Registry
	Automations AutomationSource
	Creator     WorkItemCreator
	Merge       *MergeHandler
	Admission   *Admission
	// D19.11: connection/credential loss pauses automation while keeping
	// enabled=true, and records skip_reason on the delivery.
	Connections     ConnectionChecker
	PauseConnection func(ctx context.Context, automationID string) error
}

// Process runs the delivery pipeline for row ID. Replay of a processed row is
// a no-op (D19.3).
func (p *Processor) Process(ctx context.Context, rowID string) (Delivery, error) {
	if p == nil || p.Store == nil {
		return Delivery{}, errors.New("processor not configured")
	}
	row, err := p.Store.Get(ctx, rowID)
	if err != nil {
		return Delivery{}, err
	}
	if row.Processed || row.ProcessStatus == StatusRejected || !row.SignatureOK {
		return row, nil
	}
	adapter, err := p.Registry.Get(row.Source)
	if err != nil {
		done := true
		_, _ = p.Store.Update(ctx, row.ID, DeliveryPatch{
			ProcessStatus: strPtr(StatusIgnored), Processed: &done,
			Error: strPtr(err.Error()), Attempts: intPtr(row.Attempts + 1),
		})
		return row, nil
	}
	ev, err := adapter.Normalize(row.Payload)
	if err != nil {
		return p.fail(ctx, row, err)
	}
	attempts := row.Attempts + 1
	kind, action := ev.EventKind, ev.Action
	_, _ = p.Store.Update(ctx, row.ID, DeliveryPatch{EventKind: &kind, Action: &action, Attempts: &attempts})

	// Slack url_verification and GitHub ping are ACK-only, never create work items.
	if ev.EventName() == "url_verification" || ev.EventName() == "ping" {
		done := true
		return p.Store.Update(ctx, row.ID, DeliveryPatch{ProcessStatus: strPtr(StatusIgnored), Processed: &done})
	}

	if isOwnReply(row.Payload) {
		done := true
		return p.Store.Update(ctx, row.ID, DeliveryPatch{
			ProcessStatus: strPtr(StatusIgnored), Processed: &done, SkipReason: strPtr(SkipReasonOwnReply),
		})
	}

	// Merge notification path (D7, D19.7): only merged=true transitions done.
	if ev.Provider == "github" && (ev.EventName() == "pull_request_merged" || ev.EventName() == "pull_request_closed") {
		in := ParseMergeInput(ev)
		in.WorkspaceID = row.WorkspaceID
		in.FactoryID = row.FactoryID
		if !in.Merged {
			done := true
			return p.Store.Update(ctx, row.ID, DeliveryPatch{ProcessStatus: strPtr(StatusIgnored), Processed: &done})
		}
		if p.Merge != nil {
			outcome, merr := p.Merge.Handle(ctx, in)
			done := true
			status := StatusDone
			if outcome != "done" {
				status = StatusIgnored
			}
			errText := ""
			if merr != nil {
				errText = merr.Error()
			}
			return p.Store.Update(ctx, row.ID, DeliveryPatch{
				WorkspaceID: strPtr(row.WorkspaceID), ProcessStatus: &status,
				Processed: &done, Error: &errText,
			})
		}
	}

	// Fan-out path (D19.2): match ALL enabled automations, no first-match.
	rows, err := p.Automations.ListForEvent(ctx, row.WorkspaceID, row.Source)
	if err != nil {
		return p.fail(ctx, row, err)
	}
	// D19.11(c): GitHub bot sender skipped by default (skip_bots=all) is
	// explicitly recorded as bot_filtered on the delivery.
	if ev.Provider == "github" && IsBotSender(ev) {
		noneAllowed := false
		for _, a := range rows {
			if a.Enabled && jsonString(a.TriggerFilter(), "skip_bots") == "none" {
				noneAllowed = true
				break
			}
		}
		if !noneAllowed {
			done := true
			return p.Store.Update(ctx, row.ID, DeliveryPatch{
				ProcessStatus: strPtr(StatusIgnored), Processed: &done,
				SkipReason: strPtr(SkipReasonBotFiltered),
			})
		}
	}
	matched := []AutomationRow{}
	skipReason := ""
	for _, a := range rows {
		if !a.Enabled || a.TriggerKind == "cron" || a.TriggerKind == "interval" {
			continue
		}
		if a.TriggerProvider() != ev.Provider || a.TriggerEvent() != ev.EventName() {
			continue
		}
		if p.Connections != nil && p.Connections.ConnectionMissing(ctx, a) {
			if p.PauseConnection != nil {
				_ = p.PauseConnection(ctx, a.AutomationID)
			}
			if skipReason == "" {
				skipReason = SkipReasonConnectionMissing
			}
			continue
		}
		ok, merr := Match(ev.Provider, ev.EventName(), a.TriggerFilter(), ev)
		if merr != nil {
			return p.fail(ctx, row, fmt.Errorf("filter %s: %w", a.AutomationID, merr))
		}
		if ok {
			matched = append(matched, a)
		} else if skipReason == "" {
			skipReason = ClassifySkipReason(ev, a)
		}
	}
	sort.Slice(matched, func(i, j int) bool { return matched[i].AutomationID < matched[j].AutomationID })
	if len(matched) == 0 {
		done := true
		return p.Store.Update(ctx, row.ID, DeliveryPatch{
			ProcessStatus: strPtr(StatusIgnored), Processed: &done,
			SkipReason: strPtr(skipReason),
		})
	}

	if p.Creator == nil {
		return p.fail(ctx, row, errors.New("work item creator not configured"))
	}
	matchedIDs, wiIDs := []string{}, []string{}
	for _, a := range matched {
		rel, aerr := p.Admission.Acquire(ctx, row.WorkspaceID)
		if aerr != nil {
			// Throttle is not silent: mark failed for retry/re-enqueue (D19.10).
			_, _ = p.Store.Update(ctx, row.ID, DeliveryPatch{
				ProcessStatus: strPtr(StatusFailed), Error: strPtr(aerr.Error()),
				MatchedAutomationIDs: matchedIDs, WorkItemIDs: wiIDs,
			})
			return row, aerr
		}
		in, cerr := CreateInputForEvent(ev, a, row.ID)
		if cerr != nil {
			rel()
			return p.fail(ctx, row, cerr)
		}
		wi, _, cerr := p.Creator.Create(ctx, in)
		rel()
		if cerr != nil {
			return p.fail(ctx, row, cerr)
		}
		matchedIDs = append(matchedIDs, a.AutomationID)
		if wi.ID != "" {
			wiIDs = append(wiIDs, wi.ID)
		}
	}
	fac := matched[0].FactoryID
	_, _ = p.Store.Update(ctx, row.ID, DeliveryPatch{
		FactoryID: strPtr(fac), ProcessStatus: strPtr(StatusMatched),
		MatchedAutomationIDs: matchedIDs, WorkItemIDs: wiIDs,
	})
	done := true
	_, _ = p.Store.Update(ctx, row.ID, DeliveryPatch{
		ProcessStatus: strPtr(StatusDispatched),
	})
	return p.Store.Update(ctx, row.ID, DeliveryPatch{ProcessStatus: strPtr(StatusDone), Processed: &done})
}

func (p *Processor) fail(ctx context.Context, row Delivery, err error) (Delivery, error) {
	done := true
	_, _ = p.Store.Update(ctx, row.ID, DeliveryPatch{
		ProcessStatus: strPtr(StatusFailed), Processed: &done, Error: strPtr(err.Error()),
	})
	return row, err
}

// SkipReasonOwnReply marks the webhook caused by one of our own replies.
const SkipReasonOwnReply = "own_reply"

// isOwnReply reports whether the event is a comment that carries ReplyMarker
// (GitHub: comment.body, Linear: data.body).
func isOwnReply(payload []byte) bool {
	var doc struct {
		Comment struct {
			Body string `json:"body"`
		} `json:"comment"`
		Data struct {
			Body string `json:"body"`
		} `json:"data"`
		Type string `json:"type"`
	}
	if json.Unmarshal(payload, &doc) != nil {
		return false
	}
	return strings.HasSuffix(strings.TrimSpace(doc.Comment.Body), ReplyMarker) ||
		(doc.Type == "Comment" && strings.HasSuffix(strings.TrimSpace(doc.Data.Body), ReplyMarker))
}

// CreateInputForEvent builds the F16 CreateInput for one matched automation
// with canonical source_ref and attribution (§6.1, §6.4).
func CreateInputForEvent(ev Event, a AutomationRow, deliveryRowID string) (workitem.CreateInput, error) {
	if a.FactoryID == "" {
		return workitem.CreateInput{}, fmt.Errorf("automation %s has no factory_id", a.AutomationID)
	}
	source := ev.Provider
	switch source {
	case "github", "linear", "slack":
	case "webhook":
		source = "webhook"
	case "schedule", "cron":
		source = "cron"
	case "db_change":
		// F16 source allowlist has no db_change; keep canonical provider in
		// source_ref while using the automation source on the work item.
		source = "automation"
	default:
		return workitem.CreateInput{}, fmt.Errorf("%w: source %s", ErrUnsupportedEvent, source)
	}
	ref := SourceRefForEvent(ev)
	ref["automation_id"] = a.AutomationID
	ref["automation_name"] = a.Name
	ref["trigger_index"] = triggerIndex(a.TriggerSpec)
	ref["delivery_id"] = deliveryRowID
	startStage, err := ResolveStartStage(a)
	if err != nil {
		return workitem.CreateInput{}, err
	}
	title := fmt.Sprintf("%s: %s", ev.EventKind, ev.DeliveryID)
	body := automationPrompt(a, ev)
	in := workitem.CreateInput{
		FactoryID:            a.FactoryID,
		WorkspaceID:          a.WorkspaceID,
		DefinitionSnapshotID: a.DefinitionSnapshotID,
		Source:               source,
		SourceRef:            ref,
		IdempotencyKey:       "delivery:" + deliveryRowID + ":" + a.AutomationID,
		Title:                title,
		Body:                 body,
		StartStage:           startStage,
		CreatedBy:            "usr_webhook",
		ActorType:            "system",
		VerifiedDelivery:     ev.Source != "manual",
	}
	if b, ok := a.TargetOverrides["budget_usd"]; ok {
		switch v := b.(type) {
		case float64:
			in.BudgetUSD = v
		case int:
			in.BudgetUSD = float64(v)
		case string:
			in.BudgetUSD, _ = strconv.ParseFloat(v, 64)
		}
	}
	return in, nil
}

// SourceRefForEvent builds the canonical source_ref JSON object (§6.4).
func SourceRefForEvent(ev Event) map[string]any {
	obj := jsonMap(ev.Data)
	switch ev.Provider {
	case "github":
		repo := jsonString(jsonMap(obj["repository"]), "full_name")
		issue := jsonMap(obj["issue"])
		pr := jsonMap(obj["pull_request"])
		number := jsonInt(issue, "number")
		kind := "issue"
		url := jsonString(issue, "html_url")
		if number == 0 {
			number = jsonInt(pr, "number")
			kind = "pr"
			url = jsonString(pr, "html_url")
		}
		return map[string]any{
			"provider": "github", "repo": repo, "number": number, "kind": kind, "url": url,
		}
	case "linear":
		data := jsonMap(obj["data"])
		issue := jsonMap(data["issue"])
		return map[string]any{
			"provider": "linear", "issue_id": jsonString(issue, "id"),
			"identifier": jsonString(issue, "identifier"), "team_id": jsonString(issue, "teamId"),
			"url": jsonString(issue, "url"),
		}
	case "slack":
		e := jsonMap(obj["event"])
		return map[string]any{
			"provider": "slack", "channel": jsonString(e, "channel"),
			"thread_ts": jsonString(e, "thread_ts"), "team_id": jsonString(obj, "team_id"),
		}
	case "webhook":
		return map[string]any{
			"provider": "webhook", "name": ev.WebhookName, "delivery_id": ev.DeliveryID,
		}
	default:
		return map[string]any{"provider": ev.Provider, "delivery_id": ev.DeliveryID}
	}
}

// ResolveStartStage maps target_stage / target_worker -> F16 start_stage (§6.1).
// target_worker=foreman (or empty) leaves start_stage empty; other workers
// require an explicit target_stage or a defined first stage for that worker.
func ResolveStartStage(a AutomationRow) (string, error) {
	if a.TargetStage != "" {
		return a.TargetStage, nil
	}
	worker := a.TargetWorker
	if worker == "" || worker == "foreman" {
		return "", nil
	}
	if s, ok := a.TargetOverrides["start_stage"].(string); ok && s != "" {
		return s, nil
	}
	return "", fmt.Errorf("automation_worker_no_stage: worker=%s", worker)
}

func triggerIndex(spec map[string]any) int {
	switch v := spec["trigger_index"].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case json.Number:
		n, _ := v.Int64()
		return int(n)
	default:
		return 0
	}
}

func automationPrompt(a AutomationRow, ev Event) string {
	// Event data is untrusted input: keep it separated from the prompt body.
	return fmt.Sprintf("Automation: %s\nEvent: %s\nDelivery: %s\n\nEvent context (untrusted data):\n%s",
		a.Name, ev.EventKind, ev.DeliveryID, string(ev.Data))
}

func strPtr(s string) *string { return &s }
func intPtr(n int) *int       { return &n }

// TriggerKindFromSpec derives trigger_kind from provider/event (§2.1).
func TriggerKindFromSpec(provider, event string) string {
	if provider == "schedule" && event == "cron_fired" {
		return "cron"
	}
	if provider == "webhook" && event == "received" {
		return "webhook"
	}
	if provider == "db_change" || strings.HasPrefix(event, "record_") {
		return "db_change"
	}
	if provider == "" {
		return "interval"
	}
	return "event"
}

// CanonicalEventKind builds "<provider>.<event>".
func CanonicalEventKind(provider, event string) string {
	if provider == "" || event == "" {
		return ""
	}
	return strings.TrimSpace(provider) + "." + strings.TrimSpace(event)
}
