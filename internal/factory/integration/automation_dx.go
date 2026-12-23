package integration

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/factory/workitem"
)

// F19-Δ1 / D19.11 & F19-Δ2 / D19.12 constants.
const (
	SkipReasonBotFiltered       = "bot_filtered"
	SkipReasonLabelMismatch     = "label_mismatch"
	SkipReasonConnectionMissing = "connection_missing"

	LastStatusPausedConnection = "paused_connection"
	LastStatusUnpublished      = "unpublished"
	LastStatusPublished        = "published"

	FireModeLive = "live"
	FireModeTest = "test"

	DefaultFireAutoPerMinute   = 10
	DefaultFireAutoHourlyQuota = 30
	DefaultFireFacHourlyQuota  = 100
)

// ErrFireInvalidRequest is returned for an invalid manual fire request.
var (
	ErrFireInvalidRequest = errors.New("fire_invalid_request")
	ErrFireRateLimited    = errors.New("fire_rate_limited")
	ErrFireQuotaExceeded  = errors.New("fire_quota_exceeded")
)

var reValidDeliveryKey = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)

// FireOptions is the /fire request body extension (F19 §6.4, D19.11).
type FireOptions struct {
	DeliveryKey     string          `json:"delivery_key,omitempty"`
	Mode            string          `json:"mode,omitempty"` // "live" | "test" (default live)
	UseLastDelivery bool            `json:"use_last_delivery,omitempty"`
	SamplePayload   json.RawMessage `json:"sample_payload,omitempty"`
	SkipWaits       bool            `json:"skip_waits,omitempty"`
	ResumeFromStage string          `json:"resume_from_stage,omitempty"`
}

// Validate normalizes and validates FireOptions.
func (o *FireOptions) Validate() error {
	if o.Mode == "" {
		o.Mode = FireModeLive
	}
	if o.Mode != FireModeLive && o.Mode != FireModeTest {
		return fmt.Errorf("%w: mode must be live or test", ErrFireInvalidRequest)
	}
	o.DeliveryKey = strings.TrimSpace(o.DeliveryKey)
	if !reValidDeliveryKey.MatchString(o.DeliveryKey) {
		return fmt.Errorf("%w: delivery_key is required", ErrFireInvalidRequest)
	}
	if len(o.SamplePayload) > 0 && !json.Valid(o.SamplePayload) {
		return fmt.Errorf("%w: sample_payload is not valid JSON", ErrFireInvalidRequest)
	}
	return nil
}

// FireLimiter enforces per-automation rate limits and per-automation /
// per-factory hourly quotas on manual /fire requests (F19-F5).
type FireLimiter struct {
	mu               sync.Mutex
	autoPerMinute    int
	autoHourlyQuota  int
	facHourlyQuota   int
	now              func() time.Time
	autoMinuteEvents map[string][]time.Time
	autoHourEvents   map[string][]time.Time
	facHourEvents    map[string][]time.Time
}

func NewFireLimiter(autoPerMin, autoHourly, facHourly int, now func() time.Time) *FireLimiter {
	if autoPerMin <= 0 {
		autoPerMin = DefaultFireAutoPerMinute
	}
	if autoHourly <= 0 {
		autoHourly = DefaultFireAutoHourlyQuota
	}
	if facHourly <= 0 {
		facHourly = DefaultFireFacHourlyQuota
	}
	if now == nil {
		now = time.Now
	}
	return &FireLimiter{
		autoPerMinute:    autoPerMin,
		autoHourlyQuota:  autoHourly,
		facHourlyQuota:   facHourly,
		now:              now,
		autoMinuteEvents: map[string][]time.Time{},
		autoHourEvents:   map[string][]time.Time{},
		facHourEvents:    map[string][]time.Time{},
	}
}

func NewFireLimiterFromEnv() *FireLimiter {
	return NewFireLimiter(
		envIntPositive("AEGIS_FIRE_AUTO_PER_MIN", DefaultFireAutoPerMinute),
		envIntPositive("AEGIS_FIRE_AUTO_HOURLY_QUOTA", DefaultFireAutoHourlyQuota),
		envIntPositive("AEGIS_FIRE_FACTORY_HOURLY_QUOTA", DefaultFireFacHourlyQuota),
		nil,
	)
}

func envIntPositive(key string, def int) int {
	if raw := os.Getenv(key); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return def
}

func (l *FireLimiter) Allow(factoryID, automationID string) error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now().UTC()
	minAgo := now.Add(-time.Minute)
	hrAgo := now.Add(-time.Hour)

	autoMin := pruneWindow(l.autoMinuteEvents[automationID], minAgo)
	if len(autoMin) >= l.autoPerMinute {
		l.autoMinuteEvents[automationID] = autoMin
		return ErrFireRateLimited
	}
	autoHr := pruneWindow(l.autoHourEvents[automationID], hrAgo)
	if len(autoHr) >= l.autoHourlyQuota {
		l.autoHourEvents[automationID] = autoHr
		return ErrFireQuotaExceeded
	}
	facHr := pruneWindow(l.facHourEvents[factoryID], hrAgo)
	if len(facHr) >= l.facHourlyQuota {
		l.facHourEvents[factoryID] = facHr
		return ErrFireQuotaExceeded
	}

	l.autoMinuteEvents[automationID] = append(autoMin, now)
	l.autoHourEvents[automationID] = append(autoHr, now)
	l.facHourEvents[factoryID] = append(facHr, now)
	return nil
}

func pruneWindow(ts []time.Time, cutoff time.Time) []time.Time {
	out := ts[:0]
	for _, t := range ts {
		if !t.Before(cutoff) {
			out = append(out, t)
		}
	}
	return out
}

// FireResult is the /fire response (D19.11).
type FireResult struct {
	Fired        int      `json:"fired"`
	WorkItemIDs  []string `json:"work_item_ids"`
	Mode         string   `json:"mode"`
	IsTest       bool     `json:"is_test"`
	ReusedStages []string `json:"reused_stages,omitempty"`
	SkipReason   string   `json:"skip_reason,omitempty"`
	DeliveryID   string   `json:"delivery_id,omitempty"`
	UsedLast     bool     `json:"used_last_delivery,omitempty"`
}

// ConnectionChecker reports whether a required connection/credential for an
// automation is missing or revoked (D19.11(c)).
type ConnectionChecker interface {
	ConnectionMissing(ctx context.Context, a AutomationRow) bool
}

// ManualFireInput carries the seams for a manual /fire execution.
type ManualFireInput struct {
	Automation  AutomationRow
	WorkspaceID string
	FactoryID   string
	PrincipalID string
	Options     FireOptions
	Store       DeliveryStore
	Creator     WorkItemCreator
	Admission   *Admission
	Limiter     *FireLimiter
	Now         func() time.Time
}

// ExecuteManualFire runs a manual fire with D19.11 options. mode="test" marks
// both delivery and work item with is_test so production F20 metrics can exclude
// them; use_last_delivery replays the payload of the latest real delivery;
// resume_from_stage sets the F16 start_stage and tags reused stages.
func ExecuteManualFire(ctx context.Context, in ManualFireInput) (FireResult, error) {
	if err := in.Options.Validate(); err != nil {
		return FireResult{}, err
	}
	if in.Store == nil || in.Creator == nil || in.Automation.AutomationID == "" || in.FactoryID == "" {
		return FireResult{}, fmt.Errorf("%w: fire not configured", ErrFireInvalidRequest)
	}
	if strings.TrimSpace(in.PrincipalID) == "" {
		return FireResult{}, fmt.Errorf("%w: principal_id is required", ErrFireInvalidRequest)
	}
	opts := in.Options
	isTest := opts.Mode == FireModeTest
	res := FireResult{Mode: opts.Mode, IsTest: isTest, WorkItemIDs: []string{}}

	key := opts.DeliveryKey
	if isTest {
		key += ":test"
	}
	extID := "manual:" + in.Automation.AutomationID + ":" + key
	if existing, gerr := in.Store.GetByExternalID(ctx, "manual", extID); gerr == nil {
		res.DeliveryID = existing.ID
		res.WorkItemIDs = existing.WorkItemIDs
		return res, nil
	}
	if in.Limiter != nil {
		if lerr := in.Limiter.Allow(in.FactoryID, in.Automation.AutomationID); lerr != nil {
			return res, lerr
		}
	}

	payload := json.RawMessage(`{"manual":true}`)
	source := in.Automation.TriggerProvider()
	if opts.UseLastDelivery {
		lookup, ok := in.Store.(LastDeliveryLookup)
		if !ok {
			return res, fmt.Errorf("%w: last_delivery_unsupported", ErrFireInvalidRequest)
		}
		last, err := lookup.LastDelivery(ctx, in.FactoryID, source, false)
		if err != nil || len(last.Payload) == 0 {
			return res, fmt.Errorf("%w: last_delivery_not_found", ErrFireInvalidRequest)
		}
		payload = last.Payload
		res.UsedLast = true
	} else if len(opts.SamplePayload) > 0 {
		payload = opts.SamplePayload
	}
	// Sample/last delivery payloads are untrusted event data; the prompt builder
	// keeps them separated from automation instructions.

	deliveryID := "dlv_manual_" + PayloadSHA256([]byte(extID))[:20]
	deliveryRow, fresh, err := in.Store.InsertIdempotent(ctx, Delivery{
		ID:            deliveryID,
		Source:        "manual",
		DeliveryID:    extID,
		WorkspaceID:   in.WorkspaceID,
		FactoryID:     in.FactoryID,
		EventKind:     CanonicalEventKind(source, in.Automation.TriggerEvent()),
		SignatureOK:   true,
		PayloadSHA256: PayloadSHA256(payload),
		Payload:       payload,
		ProcessStatus: StatusAccepted,
		IsTest:        isTest,
	})
	if err != nil {
		return res, err
	}
	res.DeliveryID = deliveryRow.ID
	if !fresh {
		res.WorkItemIDs = deliveryRow.WorkItemIDs
		return res, nil
	}
	if in.Admission != nil {
		rel, aerr := in.Admission.Acquire(ctx, in.WorkspaceID)
		if aerr != nil {
			_, _ = in.Store.Update(ctx, deliveryRow.ID, DeliveryPatch{ProcessStatus: strPtr(StatusFailed)})
			return res, aerr
		}
		defer rel()
	}
	ev := Event{
		Source: "manual", Provider: source,
		EventKind: deliveryRow.EventKind, Action: in.Automation.TriggerEvent(),
		DeliveryID: extID, Data: payload,
	}
	createIn, err := CreateInputForEvent(ev, in.Automation, deliveryRow.ID)
	if err == nil {
		createIn.Source = "automation"
		createIn.CreatedBy = in.PrincipalID
		createIn.ActorType = "human"
		if createIn.SourceRef == nil {
			createIn.SourceRef = map[string]any{}
		}
		createIn.SourceRef["mode"] = opts.Mode
		if isTest {
			createIn.SourceRef["is_test"] = true
		}
		if opts.SkipWaits {
			createIn.SourceRef["skip_waits"] = true
		}
		if opts.ResumeFromStage != "" {
			createIn.StartStage = opts.ResumeFromStage
			createIn.SourceRef["resume_from_stage"] = opts.ResumeFromStage
			createIn.SourceRef["reused"] = true
			res.ReusedStages = []string{opts.ResumeFromStage}
		}
	}
	var wi workitem.WorkItem
	if err == nil {
		wi, _, err = in.Creator.Create(ctx, createIn)
	}
	if err != nil {
		_, _ = in.Store.Update(ctx, deliveryRow.ID, DeliveryPatch{ProcessStatus: strPtr(StatusFailed)})
		return res, err
	}
	wiID := wi.ID
	done := true
	_, _ = in.Store.Update(ctx, deliveryRow.ID, DeliveryPatch{
		ProcessStatus: strPtr(StatusDone), Processed: &done,
		WorkItemIDs: []string{wiID}, IsTest: boolPtr(isTest),
	})
	res.Fired = 1
	res.WorkItemIDs = []string{wiID}
	return res, nil
}

// IsBotSender reports a GitHub bot sender under the default skip_bots=all rule.
func IsBotSender(ev Event) bool {
	if ev.Provider != "github" {
		return false
	}
	return skipBots(jsonMap(ev.Data), "all", ev, MatchOptions{})
}

// ClassifySkipReason explains why a delivery or automation was skipped. It only
// returns a reason when it can be attributed confidently; an ordinary non-match
// stays empty rather than guessing (D19.11(b)).
func ClassifySkipReason(ev Event, a AutomationRow) string {
	if ev.Provider == "github" {
		skip := "all"
		if raw, ok := a.TriggerSpec["filter"].(map[string]any); ok {
			if s, ok := raw["skip_bots"].(string); ok {
				skip = s
			}
		}
		if skipBots(jsonMap(ev.Data), skip, ev, MatchOptions{}) {
			return SkipReasonBotFiltered
		}
	}
	f := a.TriggerFilter()
	if labels, ok := f["labels"]; ok && !isEmptyValue(labels) {
		inVals, _ := extractValues(ev.Provider, ev.EventName(), "labels", ev)
		ok, merr := matchValues(labels, inVals, nil)
		if merr == nil && !ok {
			return SkipReasonLabelMismatch
		}
	}
	return ""
}

// IsTestDelivery / IsTestSourceRef identify test-run artifacts so production
// metrics (F20) can exclude them.
func IsTestDelivery(d Delivery) bool { return d.IsTest }

func IsTestSourceRef(ref map[string]any) bool {
	b, _ := ref["is_test"].(bool)
	return b
}

func boolPtr(b bool) *bool { return &b }
