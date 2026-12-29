// Package router - F19 inbound webhook ingress (D19.1-D19.3, spec §5).
//
// POST /api/v1/webhooks/:source is mounted on the Fiber root (outside the
// bearer group) alongside F5 POST /api/v1/webhooks/approvals. The static F5
// route wins on "approvals"; this handler additionally guards that name so it
// can never shadow F5. Raw body is verified BEFORE any JSON parse; there is
// no development default secret (503 secret_unconfigured).
package router

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/redact"
	"github.com/gofiber/fiber/v3"
)

const f19MaxWebhookBody = 1 << 20 // 1 MiB

// IntegrationEnqueuer enqueues async "integration:deliver" work.
type IntegrationEnqueuer interface {
	EnqueueIntegration(ctx context.Context, deliveryRowID, source string) error
}

// WebhookDeps wires the F19 webhook ingress handler.
type WebhookDeps struct {
	Store      integration.DeliveryStore
	Registry   *integration.Registry
	Secrets    *integration.SecretResolver
	Bindings   integration.WebhookBindingStore
	Enqueuer   IntegrationEnqueuer
	Admission  *integration.Admission
	Ledger     audit.Ledger
	RecordCall func(context.Context, automation.WebhookCallRecord)
	OpsDB      *OpsPGStore
	MsgIdem    *cluster.IdempotencyStore
	RateLimit  int // requests/min per (source, IP); 0 = disabled
	Now        func() time.Time
	rateMu     *sync.Mutex // a pointer: WebhookDeps is passed by value
	buckets    map[string]f19Bucket
	limiter    *redact.MemoryRateLimiter // DF-19 / R40: per-caller + global ceiling + Retry-After
}

type f19Bucket struct {
	tokens float64
	at     time.Time
}

// RegisterFactoryWebhookRoutes mounts POST /api/v1/webhooks/:source and
// POST /api/v1/webhooks/:source/:connection_id on app root.
// Register BEFORE the bearer group. /webhooks/approvals is passed on to F5.
func RegisterFactoryWebhookRoutes(app *fiber.App, deps WebhookDeps) {
	if app == nil || deps.Store == nil || deps.Registry == nil {
		return
	}
	if deps.Secrets == nil {
		deps.Secrets = integration.NewSecretResolver("", "")
	}
	if deps.RateLimit <= 0 {
		deps.RateLimit = 120
	}
	deps.buckets = map[string]f19Bucket{}
	deps.rateMu = &sync.Mutex{}
	if deps.Now == nil {
		deps.Now = time.Now
	}
	deps.limiter = &redact.MemoryRateLimiter{
		Window:       time.Minute,
		PerCallerMax: int64(deps.RateLimit),
		GlobalMax:    int64(deps.RateLimit * 10),
		Now:          deps.Now,
	}
	app.Post("/api/v1/webhooks/:source", func(c fiber.Ctx) error {
		if c.Params("source") == "approvals" {
			return c.Next()
		}
		return f19WebhookHandler(c, &deps, "")
	})
	app.Post("/api/v1/webhooks/:source/:connection_id", func(c fiber.Ctx) error {
		return f19WebhookHandler(c, &deps, c.Params("connection_id"))
	})
}

func f19WebhookHandler(c fiber.Ctx, deps *WebhookDeps, connID string) error {
	source := c.Params("source")
	// Never shadow F5 approvals route (§5.1).
	if source == "approvals" || !integration.IsValidSourceName(source) {
		if connID != "" {
			return f19Err(c, http.StatusUnauthorized, "webhook_unverified")
		}
		return f19Err(c, http.StatusNotFound, "unknown_source")
	}
	if !f19AllowRate(c, deps, source) {
		return f19Err(c, http.StatusTooManyRequests, "rate_limited")
	}
	raw := c.Body()
	if len(raw) > f19MaxWebhookBody {
		return f19Err(c, http.StatusRequestEntityTooLarge, "payload_too_large")
	}
	payloadSHA := integration.PayloadSHA256(raw)

	adapter, err := deps.Registry.Get(source)
	if err != nil {
		if connID != "" {
			return f19Err(c, http.StatusUnauthorized, "webhook_unverified")
		}
		if errors.Is(err, integration.ErrNotImplemented) {
			return f19Err(c, http.StatusNotImplemented, "not_implemented")
		}
		return f19Err(c, http.StatusNotFound, "unknown_source")
	}
	scheme, secretName := f19SchemeFor(source, adapter)
	_, isCustom := adapter.(*integration.CustomAdapter)
	hdr := f19RequestHeader(c)
	query := f19QueryValues(c)

	var (
		boundWorkspace string
		boundFactory   string
		boundConnID    string
	)
	if connID != "" {
		// F19-F4: connection-bound ingress eliminates ambiguity & existence oracles.
		if !integration.IsValidConnectionID(connID) || deps.Bindings == nil {
			return f19Err(c, http.StatusUnauthorized, "webhook_unverified")
		}
		binding, berr := deps.Bindings.GetByConnection(c.Context(), connID)
		if berr != nil || !binding.Enabled || binding.Source != source || binding.WorkspaceID == "" {
			return f19Err(c, http.StatusUnauthorized, "webhook_unverified")
		}
		sec := f19ResolveBindingSecret(deps.Secrets, binding, source, secretName)
		if !sec.Configured {
			return f19Err(c, http.StatusUnauthorized, "webhook_unverified")
		}
		verifier, verr := integration.NewVerifier(scheme, sec.Value)
		if verr != nil {
			return f19Err(c, http.StatusUnauthorized, "webhook_unverified")
		}
		if verr := verifier.Verify(hdr, raw, query); verr != nil {
			f19RecordRejected(c, deps, source, binding.WorkspaceID, binding.FactoryID, binding.ConnectionID, raw, hdr, payloadSHA)
			return f19Err(c, http.StatusUnauthorized, "webhook_unverified")
		}
		boundWorkspace = binding.WorkspaceID
		boundFactory = binding.FactoryID
		boundConnID = binding.ConnectionID
	} else {
		// Bare /webhooks/:source path: never trust ?workspace_id= hint (F19-F4).
		var candidates []integration.WebhookBinding
		if deps.Bindings != nil {
			candidates, _ = deps.Bindings.ListBySource(c.Context(), source)
		}
		if len(candidates) > 0 {
			var matched []integration.WebhookBinding
			for _, cand := range candidates {
				sec := f19ResolveBindingSecret(deps.Secrets, cand, source, secretName)
				if !sec.Configured {
					continue
				}
				verifier, verr := integration.NewVerifier(scheme, sec.Value)
				if verr != nil {
					continue
				}
				if verifier.Verify(hdr, raw, query) == nil {
					matched = append(matched, cand)
				}
			}
			// Uniform response when unverified or ambiguous across >1 workspace
			// (no 409/503 existence oracle).
			if len(matched) != 1 {
				return f19Err(c, http.StatusUnauthorized, "webhook_unverified")
			}
			boundWorkspace = matched[0].WorkspaceID
			boundFactory = matched[0].FactoryID
			boundConnID = matched[0].ConnectionID
		} else {
			secret := deps.Secrets.Resolve("", source, secretName)
			if !secret.Configured {
				if isCustom {
					return f19Err(c, http.StatusNotFound, "unknown_source")
				}
				return f19Err(c, http.StatusServiceUnavailable, "secret_unconfigured")
			}
			verifier, verr := integration.NewVerifier(scheme, secret.Value)
			if verr != nil {
				if isCustom {
					return f19Err(c, http.StatusNotFound, "unknown_source")
				}
				return f19Err(c, http.StatusServiceUnavailable, "secret_unconfigured")
			}
			if verr := verifier.Verify(hdr, raw, query); verr != nil {
				f19RecordRejected(c, deps, source, "", "", "", raw, hdr, payloadSHA)
				if isCustom {
					return f19Err(c, http.StatusUnauthorized, "webhook_unverified")
				}
				code := integration.ErrorCode(verr)
				if code == "timestamp_skew" {
					code = "bad_signature"
				}
				return f19Err(c, http.StatusUnauthorized, code)
			}
		}
	}

	// Verify succeeded -> minimal parse (§5.4 step 2).
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return f19Err(c, http.StatusBadRequest, "invalid_payload")
	}
	extID, eventName := f19ExtractDeliveryAndEvent(source, raw, hdr, doc, payloadSHA, adapter)
	if extID == "" || eventName == "" {
		return f19Err(c, http.StatusBadRequest, "invalid_payload")
	}
	// F17-Δ8 #68 + Δ13 #199 + Δ8 #64: Anti-loop bot self-reply suppression,
	// channel scope isolation, and asker context annotation.
	botActorID := os.Getenv("AEGIS_BOT_ACTOR_ID")
	eventActor := integration.JSONString(doc, "sender")
	if eventActor == "" {
		eventActor = integration.JSONString(integration.JSONMap(doc["event"]), "user")
	}
	if automation.IsSelfTriggeredEvent(botActorID, eventActor, nil, "") {
		if deps.RecordCall != nil {
			deps.RecordCall(c.Context(), automation.WebhookCallRecord{
				CallID: "self_" + payloadSHA[:16] + "_" + source,
				RuleID: boundConnIDOr(boundConnID, source), Source: source,
				Outcome: "skipped", SkipReason: "self_triggered_loop", ReceivedAt: deps.Now().UTC(),
			})
		}
		return c.Status(http.StatusOK).JSON(fiber.Map{"status": "ignored", "reason": "self_triggered_loop"})
	}
	chEvent := automation.ChannelEvent{
		Channel: source,
		SubChan: integration.JSONString(integration.JSONMap(doc["event"]), "channel"),
		Text:    integration.JSONString(integration.JSONMap(doc["event"]), "text"),
		Sender:  eventActor,
		Action:  integration.JSONString(doc, "action"),
	}
	var (
		scopeKey      string
		askerPrompt   string
		needsApproval bool
	)
	if rawRule, hasRule := doc["channel_trigger"].(map[string]any); hasRule {
		rule := automation.ChannelTriggerRule{Channel: source}
		if rb, rerr := json.Marshal(rawRule); rerr == nil {
			var parsedRule automation.ChannelTriggerRule
			if json.Unmarshal(rb, &parsedRule) == nil && parsedRule.Channel != "" {
				rule = parsedRule
			}
		}
		var allowed bool
		allowed, scopeKey, askerPrompt, needsApproval = automation.EvaluateChannelIntake(boundWorkspace, rule, chEvent, botActorID, nil, "")
		if !allowed {
			if deps.RecordCall != nil {
				deps.RecordCall(c.Context(), automation.WebhookCallRecord{
					CallID: "flt_" + payloadSHA[:16] + "_" + source,
					RuleID: boundConnIDOr(boundConnID, source), Source: source,
					Outcome: "skipped", SkipReason: "channel_trigger_filtered", ReceivedAt: deps.Now().UTC(),
				})
			}
			return c.Status(http.StatusOK).JSON(fiber.Map{"status": "ignored", "reason": "channel_trigger_filtered"})
		}
	} else {
		scopeKey = automation.ChannelHistoryScopeKey(boundWorkspace, source, chEvent.SubChan)
		needsApproval = automation.RequiresExternalApproval(chEvent)
		askerPrompt = automation.FormatConnectorAskerContext(automation.AskerContext{
			Channel: source, Place: chEvent.SubChan, SenderID: eventActor, CanMutate: !needsApproval,
		})
	}
	if doc != nil && (scopeKey != "" || askerPrompt != "") {
		doc["aegis_intake"] = map[string]any{
			"scope_key":      scopeKey,
			"asker_prompt":   askerPrompt,
			"needs_approval": needsApproval,
		}
		if enriched, merr := json.Marshal(doc); merr == nil {
			raw = enriched
		}
	}
	// F17-Δ21 #381: Cross-gateway messaging idempotency key claim (0027).
	if deps.OpsDB != nil {
		if freshKey, kerr := deps.OpsDB.ClaimMessagingIdempotencyKey(c.Context(), source+":"+extID, deps.Now().UTC(), 24*time.Hour); kerr == nil && !freshKey {
			return c.Status(http.StatusOK).JSON(fiber.Map{"status": "duplicate", "delivery_id": extID})
		}
	} else if deps.MsgIdem != nil {
		if !deps.MsgIdem.Claim(source+":"+extID, deps.Now().UTC(), 24*time.Hour) {
			return c.Status(http.StatusOK).JSON(fiber.Map{"status": "duplicate", "delivery_id": extID})
		}
	}
	ledgerDeliveryID := extID
	rowID := "dlv_" + payloadSHA[:20]
	if boundConnID != "" {
		ledgerDeliveryID = "conn:" + boundConnID + ":" + extID
		rowID = "dlv_" + integration.PayloadSHA256([]byte(boundConnID + ":" + payloadSHA))[:20]
	}
	row := integration.Delivery{
		ID:            rowID,
		Source:        source,
		DeliveryID:    ledgerDeliveryID,
		WorkspaceID:   boundWorkspace,
		FactoryID:     boundFactory,
		EventKind:     integration.CanonicalEventKind(f19ProviderFor(source), eventName),
		Action:        eventName,
		SignatureOK:   true,
		PayloadSHA256: payloadSHA,
		Payload:       json.RawMessage(raw),
		ProcessStatus: integration.StatusAccepted,
	}
	var fresh bool
	if attributed, ok := deps.Store.(interface {
		InsertIdempotentAttributed(context.Context, *integration.Admission, string, string, string, integration.Delivery) (integration.Delivery, bool, error)
	}); ok && deps.Admission != nil {
		row, fresh, err = attributed.InsertIdempotentAttributed(c.Context(), deps.Admission,
			source, ledgerDeliveryID, "usr_webhook", row)
	} else {
		row, fresh, err = deps.Store.InsertIdempotent(c.Context(), row)
	}
	if err != nil {
		return f19Err(c, http.StatusInternalServerError, "delivery_store_error")
	}
	if !fresh {
		// Replay: return the prior outcome, re-enqueue only if failed with attempts<3.
		if row.ProcessStatus == integration.StatusFailed && row.Attempts < 3 && deps.Enqueuer != nil {
			_ = deps.Enqueuer.EnqueueIntegration(c.Context(), row.ID, source)
		}
		if deps.RecordCall != nil {
			deps.RecordCall(c.Context(), automation.WebhookCallRecord{
				CallID: row.ID + ":dup:" + time.Now().UTC().Format("150405.000000"),
				RuleID: boundConnIDOr(boundConnID, source), Source: source,
				Outcome: "skipped", SkipReason: "duplicate", ReceivedAt: deps.Now().UTC(),
			})
		}
		return c.Status(http.StatusOK).JSON(fiber.Map{
			"status": "duplicate", "delivery_id": row.ID,
			"process_status": row.ProcessStatus, "work_item_ids": row.WorkItemIDs,
		})
	}
	if deps.Ledger != nil {
		_, _ = deps.Ledger.Append(c.Context(), audit.Event{
			WorkspaceID: boundWorkspace, PrincipalID: "usr_webhook", Action: "integration.webhook.received", Outcome: "ok",
		})
	}
	// Probe challenges ACK 200 without creating work items (§5.1).
	if eventName == "url_verification" || eventName == "ping" {
		done := true
		_, _ = deps.Store.Update(c.Context(), row.ID, integration.DeliveryPatch{
			ProcessStatus: strPtrF19(integration.StatusIgnored), Processed: &done,
		})
		if deps.RecordCall != nil {
			deps.RecordCall(c.Context(), automation.WebhookCallRecord{
				CallID: row.ID, RuleID: boundConnIDOr(boundConnID, source), Source: source,
				Outcome: "skipped", SkipReason: eventName, ReceivedAt: deps.Now().UTC(),
			})
		}
		if challenge, ok := doc["challenge"].(string); ok {
			return c.JSON(fiber.Map{"challenge": challenge})
		}
		return c.JSON(fiber.Map{"status": "pong"})
	}
	if deps.Enqueuer != nil {
		if err := deps.Enqueuer.EnqueueIntegration(c.Context(), row.ID, source); err != nil {
			_, _ = deps.Store.Update(c.Context(), row.ID, integration.DeliveryPatch{
				ProcessStatus: strPtrF19(integration.StatusFailed),
			})
			if deps.RecordCall != nil {
				deps.RecordCall(c.Context(), automation.WebhookCallRecord{
					CallID: row.ID, RuleID: boundConnIDOr(boundConnID, source), Source: source,
					Outcome: "failed", SkipReason: "enqueue_failed", ReceivedAt: deps.Now().UTC(),
				})
			}
			return f19Err(c, http.StatusServiceUnavailable, "enqueue_failed")
		}
	}
	if deps.RecordCall != nil {
		deps.RecordCall(c.Context(), automation.WebhookCallRecord{
			CallID: row.ID, RuleID: boundConnIDOr(boundConnID, source), Source: source,
			Outcome: "accepted", ReceivedAt: deps.Now().UTC(),
		})
	}
	return c.Status(fiber.StatusAccepted).JSON(fiber.Map{
		"status": "accepted", "delivery_id": row.ID, "external_delivery_id": extID,
	})
}

func boundConnIDOr(connID, source string) string {
	if connID != "" {
		return connID
	}
	return source
}

func f19ResolveBindingSecret(resolver *integration.SecretResolver, b integration.WebhookBinding, source, defaultSecretName string) integration.SecretConfig {
	if len(b.Secret) > 0 {
		return integration.SecretConfig{Configured: true, Value: b.Secret}
	}
	secName := b.SecretName
	if secName == "" {
		secName = defaultSecretName
	}
	return resolver.ResolveForConnection(b.WorkspaceID, b.ConnectionID, source, secName)
}

func f19RecordRejected(c fiber.Ctx, deps *WebhookDeps, source, wsID, facID, connID string, raw []byte, hdr http.Header, payloadSHA string) {
	extID := f19BestEffortDeliveryID(source, raw, hdr, "")
	if extID == "" {
		extID = "sha256:" + payloadSHA
	}
	if connID != "" {
		extID = "conn:" + connID + ":" + extID
	}
	_, _, _ = deps.Store.InsertIdempotent(c.Context(), integration.Delivery{
		ID:            "dlv_rej_" + payloadSHA[:16] + "_" + source,
		Source:        source,
		DeliveryID:    extID,
		WorkspaceID:   wsID,
		FactoryID:     facID,
		SignatureOK:   false,
		PayloadSHA256: payloadSHA,
		ProcessStatus: integration.StatusRejected,
		Processed:     true,
	})
	if deps.Ledger != nil {
		_, _ = deps.Ledger.Append(c.Context(), audit.Event{
			WorkspaceID: wsID, PrincipalID: "usr_webhook", Action: "integration.webhook.received", Outcome: "rejected",
		})
	}
	if deps.RecordCall != nil {
		deps.RecordCall(c.Context(), automation.WebhookCallRecord{
			CallID: "rej_" + payloadSHA[:16] + "_" + source + "_" + time.Now().UTC().Format("150405.000000"),
			RuleID: boundConnIDOr(connID, source), Source: source,
			Outcome: "failed", SkipReason: "signature_rejected", ReceivedAt: deps.Now().UTC(),
		})
	}
}

func f19Err(c fiber.Ctx, status int, code string) error {
	return c.Status(status).JSON(fiber.Map{"error": code})
}

func strPtrF19(s string) *string { return &s }

func f19SchemeFor(source string, adapter integration.Adapter) (string, string) {
	if ca, ok := adapter.(*integration.CustomAdapter); ok {
		return ca.Scheme(), ca.Config().SecretName
	}
	scheme, _ := integration.SchemeForSource(source)
	return scheme, ""
}

func f19ProviderFor(source string) string {
	switch source {
	case "github", "linear", "slack":
		return source
	default:
		return "webhook"
	}
}

func f19RequestHeader(c fiber.Ctx) http.Header {
	h := http.Header{}
	req := c.Request()
	req.Header.VisitAll(func(k, v []byte) {
		h.Add(string(k), string(v))
	})
	return h
}

func f19QueryValues(c fiber.Ctx) url.Values {
	q := url.Values{}
	c.Request().URI().QueryArgs().VisitAll(func(k, v []byte) {
		q.Add(string(k), string(v))
	})
	return q
}

func f19ExtractDeliveryAndEvent(source string, raw []byte, hdr http.Header, doc map[string]any, sha string, adapter integration.Adapter) (string, string) {
	var extID, eventName string
	switch source {
	case "github":
		extID = hdr.Get("X-GitHub-Delivery")
		eventName = hdr.Get("X-GitHub-Event")
	case "linear":
		extID = integration.JSONString(doc, "webhookId")
		if extID == "" {
			extID = hdr.Get("Linear-Delivery")
		}
		eventName = integration.JSONString(doc, "type")
		if eventName == "" {
			eventName = hdr.Get("Linear-Event")
		}
	case "slack":
		extID = integration.JSONString(doc, "event_id")
		eventName = integration.JSONString(integration.JSONMap(doc["event"]), "type")
		if eventName == "" && integration.JSONString(doc, "type") == "url_verification" {
			eventName = "url_verification"
			if extID == "" {
				extID = "challenge:" + integration.JSONString(doc, "challenge")
			}
		}
	default:
		if ca, ok := adapter.(*integration.CustomAdapter); ok {
			hdrName := ca.Config().DeliveryIDHeader
			if hdrName != "" {
				extID = hdr.Get(hdrName)
			}
		}
		if extID == "" {
			extID = hdr.Get("X-AEGIS-Delivery")
		}
		if extID == "" {
			extID = integration.JSONString(doc, "delivery_id")
		}
		if extID == "" {
			extID = integration.JSONString(doc, "deliveryId")
		}
		if extID == "" {
			extID = integration.JSONString(doc, "webhookId")
		}
		eventName = "received"
	}
	if extID == "" {
		extID = "sha256:" + sha
	}
	return extID, eventName
}

func f19BestEffortDeliveryID(source string, raw []byte, hdr http.Header, sha string) string {
	if hdr != nil {
		switch source {
		case "github":
			if v := hdr.Get("X-GitHub-Delivery"); v != "" {
				return v
			}
		case "linear":
			if v := hdr.Get("Linear-Delivery"); v != "" {
				return v
			}
		default:
			if v := hdr.Get("X-AEGIS-Delivery"); v != "" {
				return v
			}
		}
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) == nil {
		for _, k := range []string{"webhookId", "event_id", "delivery_id", "deliveryId"} {
			if v := integration.JSONString(doc, k); v != "" {
				return v
			}
		}
	}
	return ""
}

func f19AllowRate(c fiber.Ctx, deps *WebhookDeps, source string) bool {
	if deps.limiter != nil {
		dec := deps.limiter.Allow(source + ":" + c.IP())
		if !dec.Allowed {
			c.Set("Retry-After", dec.RetryAfterHeader())
			return false
		}
		return true
	}
	deps.rateMu.Lock()
	defer deps.rateMu.Unlock()
	key := source + ":" + c.IP()
	now := deps.Now().UTC()
	limit := float64(deps.RateLimit)
	b, ok := deps.buckets[key]
	if !ok {
		b = f19Bucket{tokens: limit, at: now}
	}
	elapsed := now.Sub(b.at).Minutes()
	if elapsed > 0 {
		b.tokens = minF19(limit, b.tokens+elapsed*limit)
		b.at = now
	}
	if b.tokens < 1 {
		deps.buckets[key] = b
		return false
	}
	b.tokens--
	deps.buckets[key] = b
	return true
}

func minF19(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}
