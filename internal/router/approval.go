package router

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"os"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/factory/selfimprove"
	"github.com/aegis/aegis/internal/metrics"
	"github.com/gofiber/fiber/v3"
)

// CreateApprovalRequest is the body of POST /api/v1/approvals.
type CreateApprovalRequest struct {
	Action      string                `json:"action"`
	RiskClass   capability.RiskClass  `json:"risk_class"`
	PrincipalID string                `json:"principal_id"`
	WorkspaceID string                `json:"workspace_id"`
	TaskID      string                `json:"task_id,omitempty"`
	RunID       string                `json:"run_id,omitempty"`
	Payload     map[string]any        `json:"payload,omitempty"`
	TTLSeconds  int                   `json:"ttl_seconds,omitempty"`
}

// DecisionRequest is the body of POST /api/v1/approvals/:id/decision.
type DecisionRequest struct {
	Decision    string `json:"decision"` // "approve" | "deny"
	Reason      string `json:"reason,omitempty"`
	OptionID    string `json:"option_id,omitempty"`
	CommandHash string `json:"command_hash,omitempty"`
	Nonce       string `json:"nonce,omitempty"`
	ConfirmText string `json:"confirm_text,omitempty"`
}

// ExpectedDestructiveConfirmText returns the confirmation phrase required by
// S4 / §9.1 before approving a destructive approval.
func ExpectedDestructiveConfirmText(approvalID string) string {
	return "APPROVE " + approvalID
}

// verifyDecisionBinding validates optional/strict A2 command_hash, A3 nonce,
// and S4 destructive typed confirmation before recording a decision.
func verifyDecisionBinding(a capability.Approval, req DecisionRequest) *DecisionAuthError {
	strict := os.Getenv("AEGIS_APPROVAL_STRICT_BINDING") == "1"
	expectedHash := a.CommandHash
	if expectedHash == "" {
		expectedHash = capability.ComputeCommandHash(a)
	}
	if req.CommandHash != "" {
		if subtle.ConstantTimeCompare([]byte(req.CommandHash), []byte(expectedHash)) != 1 {
			return &DecisionAuthError{StatusCode: fiber.StatusConflict, Code: "approval.hash_mismatch", Message: "command_hash does not match approval payload"}
		}
	} else if strict {
		return &DecisionAuthError{StatusCode: fiber.StatusConflict, Code: "approval.hash_required", Message: "command_hash is required (strict binding enabled)"}
	}
	if req.Nonce != "" {
		if a.Nonce != "" && subtle.ConstantTimeCompare([]byte(req.Nonce), []byte(a.Nonce)) != 1 {
			return &DecisionAuthError{StatusCode: fiber.StatusConflict, Code: "approval.nonce_mismatch", Message: "nonce does not match approval record"}
		}
	} else if strict && a.Nonce != "" {
		return &DecisionAuthError{StatusCode: fiber.StatusConflict, Code: "approval.nonce_required", Message: "nonce is required (strict binding enabled)"}
	}
	if req.Decision == "approve" && a.RiskClass == capability.RiskDestructive {
		expected := ExpectedDestructiveConfirmText(a.ID)
		if req.ConfirmText != "" {
			if strings.TrimSpace(req.ConfirmText) != expected {
				return &DecisionAuthError{StatusCode: fiber.StatusConflict, Code: "approval.confirm_mismatch", Message: fmt.Sprintf("confirm_text must equal %q", expected)}
			}
		} else if strict {
			return &DecisionAuthError{StatusCode: fiber.StatusConflict, Code: "approval.confirm_required", Message: fmt.Sprintf("confirm_text (%q) is required to approve destructive actions", expected)}
		}
	}
	return nil
}

// registerGetApprovalByID mounts GET /api/v1/approvals/:id with workspace
// scoping (returning 404 when missing or inaccessible).
func registerGetApprovalByID(api fiber.Router, store ApprovalStore) {
	api.Get("/approvals/:id", func(c fiber.Ctx) error {
		id := c.Params("id")
		// /approvals/cards is mounted later and would be shadowed by :id.
		if id == "cards" {
			return c.Next()
		}
		a, err := store.Get(c.Context(), id)
		if err != nil {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": err.Error(), "code": "approval.not_found"})
		}
		if len(accessibleApprovals(c, []capability.Approval{a})) == 0 {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "approval not found", "code": "approval.not_found"})
		}
		a.MarkExpiredIfDue()
		if a.CommandHash == "" {
			a.CommandHash = capability.ComputeCommandHash(a)
		}
		if len(a.AuthorityChain) == 0 && a.PrincipalID != "" {
			a.AuthorityChain = []string{a.PrincipalID}
		}
		return c.JSON(a)
	})
}

// F20ApprovalDeps is set by the gateway when F20 is wired. It enables the
// reviewer-pool guard and decision hook for factory.improvement approvals.
var F20ApprovalDeps *F20Deps

// RegisterApprovalRoutes attaches /api/v1/approvals.
// store is the persistence layer (interface so tests can inject in-memory).
//
// P1-C4: Update is required so the P0-C3 decision endpoint can persist
// state transitions (pending → approved/denied/expired). The pre-fix
// interface only had Create/Get/List, so every Approve/Deny mutated a
// local copy that was discarded. The migration
// db/migrations/0008_drop_immutable_triggers.sql drops the BEFORE
// UPDATE triggers that previously made this impossible.
type ApprovalStore interface {
	Create(ctx context.Context, a capability.Approval) error
	Get(ctx context.Context, id string) (capability.Approval, error)
	List(ctx context.Context, state capability.ApprovalState, workspace string) ([]capability.Approval, error)
	Update(ctx context.Context, a capability.Approval) error
}

func RegisterApprovalRoutes(api fiber.Router, store ApprovalStore, ledger audit.Ledger) {
	registerMeRoute(api)
	api.Post("/approvals", func(c fiber.Ctx) error {
		req, requester, status, refusal := readApprovalRequest(c)
		if refusal != nil {
			return c.Status(status).JSON(refusal)
		}
		ttl := time.Duration(req.TTLSeconds) * time.Second
		if ttl <= 0 {
			ttl = 1 * time.Hour
		}
		a := capability.Approval{
			ID:          fmt.Sprintf("apr_%d", time.Now().UnixNano()),
			TaskID:      req.TaskID,
			RunID:       req.RunID,
			PrincipalID: requester,
			AuthorityChain: authorityChain(c.Context(), requester, req.WorkspaceID),
			WorkspaceID: req.WorkspaceID,
			Action:      req.Action,
			RiskClass:   req.RiskClass,
			Payload:     req.Payload,
			State:       capability.ApprovalPending,
			ExpiresAt:   time.Now().Add(ttl),
			CreatedAt:   time.Now(),
		}
		a.EnsureBinding()
		if err := store.Create(c.Context(), a); err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		maybeAutoApproveAndNotifyCard(c.Context(), store, ledger, &a)
		return c.Status(fiber.StatusCreated).JSON(a)
	})

	api.Post("/approvals/:id/decision", func(c fiber.Ctx) error {
		id := c.Params("id")
		var req DecisionRequest
		if err := json.Unmarshal(c.Body(), &req); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "bad json"})
		}
		a, err := store.Get(c.Context(), id)
		if err != nil {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": err.Error()})
		}
		before := a
		a.MarkExpiredIfDue()
		// P0-C3 fix: derive the decider from the verified principal
		// and run a typed authorization check (S7, N4, workspace scoping)
		// BEFORE letting the decision through. Replaces the prior
		// hardcoded "usr_webhook" / "usr_webui".
		principal, _ := auth.PrincipalFrom(c)
		if F20ApprovalDeps != nil {
			if err := F20ApprovalGuard(c.Context(), *F20ApprovalDeps, principal, a); err != nil {
				if de, ok := err.(*DecisionAuthError); ok {
					return c.Status(de.StatusCode).JSON(fiber.Map{"error": de.Message, "code": de.Code})
				}
				return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "reviewer_not_eligible"})
			}
		}
		if err := AuthorizeDecision(principal, a); err != nil {
			if de, ok := err.(*DecisionAuthError); ok {
				return c.Status(de.StatusCode).JSON(fiber.Map{
					"error": de.Message,
					"code":  de.Code,
				})
			}
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		if be := verifyDecisionBinding(a, req); be != nil {
			return c.Status(be.StatusCode).JSON(fiber.Map{"error": be.Message, "code": be.Code})
		}
		var action string
		decidedBy := principal.ID
		switch req.Decision {
		case "approve":
			if err := a.Approve(decidedBy, req.Reason, c.Context()); err != nil {
				return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": err.Error()})
			}
			action = "approval.approve"
		case "deny":
			if err := a.Deny(decidedBy, req.Reason, c.Context()); err != nil {
				return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": err.Error()})
			}
			action = "approval.deny"
		default:
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "decision must be approve|deny"})
		}
		if ok, err := commitDecision(c, store, ledger, a, before, action, decidedBy, req.OptionID); !ok {
			return err
		}
		return c.JSON(a)
	})

	api.Get("/approvals", func(c fiber.Ctx) error {
		ws := c.Query("workspace_id")
		state := capability.ApprovalState(c.Query("state"))
		items, err := store.List(c.Context(), state, ws)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"items": accessibleApprovals(c, items)})
	})
	registerGetApprovalByID(api, store)
}

// commitDecision records a decision that is already authorized and applied to
// a. The console and the decision webhook both end here. ok=false means the
// error response has been written.
//
// The audit entry comes BEFORE persisting, and fails closed. Migration
// db/migrations/0008_drop_immutable_triggers.sql dropped the BEFORE
// UPDATE/DELETE triggers on approvals, so the tamper-evident ledger is the only
// record of who decided what. A decision the ledger cannot record must neither
// be reported as successful nor persisted.
//
// Residual window (deliberate, and the safer direction): if the append succeeds
// but the persist fails, the ledger holds an intent record for a decision that
// did not land, and the caller still receives an error. A nil ledger (dev
// wiring) skips the append; production injects PostgresLedger.
func commitDecision(c fiber.Ctx, store ApprovalStore, ledger audit.Ledger, a, before capability.Approval, action, decidedBy, optionID string) (bool, error) {
	if ledger != nil {
		ev := auditEventFor(a, action, decidedBy)
		ev.RunStartedBy = runStarter(a)
		if _, err := ledger.Append(c.Context(), ev); err != nil {
			return false, c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
				"error": "audit ledger unavailable; decision not recorded",
				"code":  "audit.unavailable",
			})
		}
	}
	// P1-C4: persist the state transition.
	if err := applyApprovalUpdate(c, store, a, before, F20ApprovalDeps); err != nil {
		return false, approvalUpdateErr(c, err)
	}
	metrics.Default.IncIntervention(a.WorkspaceID, "", action)
	if ApprovalCardHook != nil {
		ApprovalCardHook(c.Context(), a, "resolved")
	}
	acp := strings.HasPrefix(a.Action, "acp.permission:")
	if PermissionReplyHook != nil && acp {
		decision := "approve"
		if action == "approval.deny" {
			decision = "deny"
		}
		if perr := PermissionReplyHook(c.Context(), a, decision, optionID, decidedBy); perr != nil {
			log.Printf("router: permission reply %s: %v", a.ID, perr)
		}
	}
	// F4 design D4: rejection propagates as run.cancel via F7 NATS subject
	// (except acp.permission:* where the daemon handles option outcome).
	if action == "approval.deny" && DenialStopsRun(a) {
		_ = EmitRunCancel(c.Context(), a.WorkspaceID, a.RunID)
	}
	return true, nil
}

// approvalUpdateWithHook is implemented by stores that can run the F20
// improvement decision hook inside the same transaction as the pending-only
// CAS update (PostgresApprovalStore).
type approvalUpdateWithHook interface {
	UpdateWithHook(ctx context.Context, a capability.Approval, hook func(context.Context) error) error
}

var errF20HookFailed = errors.New("f20 decision hook failed")

// ApprovalCardHook is notified when an approval is created ("open") or decided
// ("resolved") so persistent approval card state tracks real broker events.
var ApprovalCardHook func(ctx context.Context, a capability.Approval, state string)

// PermissionReplyHook publishes cross-process ACP onPermission decisions back
// to the waiting node daemon over NATS (§4.3).
var PermissionReplyHook func(ctx context.Context, a capability.Approval, decision, optionID, decidedBy string) error

// applyApprovalUpdate persists the decision and runs the F20 improvement hook
// fail-closed (F20-F3). Stores implementing UpdateWithHook run the CAS update
// and the hook in one transaction; other stores get a compensating revert when
// the hook fails so the approval is never left approved while its proposal was
// not updated.
func applyApprovalUpdate(c fiber.Ctx, store ApprovalStore, a, before capability.Approval, deps *F20Deps) error {
	var hook func(context.Context) error
	if deps != nil && a.Action == selfimprove.ActionImprovement {
		hook = func(ctx context.Context) error {
			if err := F20ApprovalDecisionHook(ctx, *deps, a); err != nil {
				log.Printf("router: F20 improvement decision hook %s: %v", a.ID, err)
				return fmt.Errorf("%w: %v", errF20HookFailed, err)
			}
			return nil
		}
	}
	if uh, ok := store.(approvalUpdateWithHook); ok {
		return uh.UpdateWithHook(c.Context(), a, hook)
	}
	if err := store.Update(c.Context(), a); err != nil {
		return err
	}
	if hook != nil {
		if err := hook(c.Context()); err != nil {
			before.State = capability.ApprovalPending
			before.DecisionBy, before.DecisionReason = "", ""
			before.DecisionAt = time.Time{}
			_ = store.Update(c.Context(), before)
			return err
		}
	}
	return nil
}

func approvalUpdateErr(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, errF20HookFailed):
		return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{
			"error": "self-improvement decision hook unavailable; decision not recorded",
			"code":  "self_improvement.hook_failed",
		})
	case errors.Is(err, approval.ErrApprovalConflict):
		return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "approval state changed", "code": "approval.conflict"})
	case errors.Is(err, approval.ErrApprovalNotFound):
		return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": err.Error(), "code": "approval.not_found"})
	default:
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "persist: " + err.Error()})
	}
}

// emitRunCancel is defined in approve.go (F4 Task 11 — real NATS publish
// via WireNATSCancel).

// auditEventFor is a stub; F3's audit middleware (passed in via Capability/AuditSink) handles real records.
func auditEventFor(a capability.Approval, action, principalID string) audit.Event {
	return audit.Event{
		OccurredAt:  time.Now(),
		WorkspaceID: a.WorkspaceID,
		PrincipalID: principalID,
		// The decider, not the requester, whose chain the approval keeps.
		AuthorityChain: []string{principalID},
		Action:      action,
		Outcome:     "ok",
		ApprovalID:  a.ID,
		TaskID:      a.TaskID,
		RunID:       a.RunID,
	}
}

// DenialStopsRun reports whether refusing a stops the run that asked. It does
// not when the agent is told and can go on without: one tool call, or a
// permission its engine handles.
func DenialStopsRun(a capability.Approval) bool {
	return a.RunID != "" && a.Action != actionMCPTool && !strings.HasPrefix(a.Action, "acp.permission:")
}

// runStarters is the run store decisions look the starter up in. RegisterRoutes
// sets it.
var runStarters cluster.RunStore

// runStarter returns who started the run a belongs to, or "" when unknown. For
// a run an agent started, that is whoever started the root of its tree.
// Deciding on your own run is allowed; the ledger only records that it happened.
func runStarter(a capability.Approval) string {
	if runStarters == nil || a.RunID == "" {
		return ""
	}
	line, ok := cluster.Lineage(runStarters, a.RunID)
	if !ok || line[0].WorkspaceID != a.WorkspaceID {
		return "" // the requester names the run, so it may not be theirs
	}
	return line[len(line)-1].StartedBy
}

// RiskRank returns an ordinal severity rank for RiskClass, failing closed (99)
// on unknown values so lexicographical string ordering never inverts risk gates.
func RiskRank(rc capability.RiskClass) int {
	switch rc {
	case capability.RiskRead:
		return 1
	case capability.RiskWriteLocal:
		return 2
	case capability.RiskWriteShared, capability.RiskEgress:
		return 3
	case capability.RiskDestructive:
		return 4
	default:
		return 99
	}
}

func maybeAutoApproveAndNotifyCard(ctx context.Context, store ApprovalStore, ledger audit.Ledger, a *capability.Approval) {
	if a == nil {
		return
	}
	cardState := "open"
	auditAction := "approval.create"
	if ApprovalAutoPolicyHook != nil && RiskRank(a.RiskClass) < RiskRank(capability.RiskWriteShared) && ApprovalAutoPolicyHook(ctx, a.PrincipalID, a.RiskClass) {
		if err := a.Approve("system:auto-policy", "agent auto-approve policy", ctx); err == nil {
			if err := store.Update(ctx, *a); err == nil {
				cardState = "resolved"
				auditAction = "approval.auto_approve"
			}
		}
	}
	if ledger != nil {
		_, _ = ledger.Append(ctx, auditEventFor(*a, auditAction, a.PrincipalID))
	}
	if ApprovalCardHook != nil {
		ApprovalCardHook(ctx, *a, cardState)
	}
}

// readApprovalRequest parses and authorizes POST /approvals. A non-nil refusal
// is the body to answer with, under status.
func readApprovalRequest(c fiber.Ctx) (req CreateApprovalRequest, requester string, status int, refusal fiber.Map) {
	deny := func(status int, body fiber.Map) (CreateApprovalRequest, string, int, fiber.Map) {
		return CreateApprovalRequest{}, "", status, body
	}
	if err := json.Unmarshal(c.Body(), &req); err != nil {
		return deny(fiber.StatusBadRequest, fiber.Map{"error": "bad json"})
	}
	if !req.RiskClass.Valid() {
		return deny(fiber.StatusBadRequest, fiber.Map{"error": "invalid risk_class"})
	}
	// Approving one of these makes the service that owns it act on the payload,
	// so only that service may create them (F16-D5, F20-F3).
	code := ""
	switch {
	case req.Action == "factory.gate":
		code = "gate_create_forbidden"
	case req.Action == selfimprove.ActionImprovement:
		code = "improvement_create_forbidden"
	case req.Action == actionMCPTool, strings.HasPrefix(req.Action, "acp.permission:"):
		code = "reserved_action"
	}
	if code != "" {
		return deny(fiber.StatusForbidden, fiber.Map{"error": "approval cannot be created via generic approvals endpoint", "code": code})
	}
	requester, err := authorizeApprovalRequester(c, req.PrincipalID)
	if err != nil {
		var de *DecisionAuthError
		if errors.As(err, &de) {
			return deny(de.StatusCode, fiber.Map{"error": de.Message, "code": de.Code})
		}
		return deny(fiber.StatusInternalServerError, fiber.Map{"error": err.Error()})
	}
	if !canAccessWorkspace(c, req.WorkspaceID) {
		return deny(fiber.StatusForbidden, fiber.Map{"error": "workspace_access_denied"})
	}
	// Denying an approval cancels its run, so the run must be the caller's too.
	if runStarters != nil && req.RunID != "" {
		if rec, ok := runStarters.Record(req.RunID); ok && !canAccessWorkspace(c, rec.WorkspaceID) {
			return deny(fiber.StatusNotFound, fiber.Map{"error": "unknown run " + req.RunID})
		}
	}
	return req, requester, 0, nil
}

// authorizeApprovalRequester returns the requester ID to store on a new
// approval. AuthorizeDecision rejects self-approval by comparing the decider
// with this ID, so a client-chosen value would let a caller file a request
// under another name and then approve it.
func authorizeApprovalRequester(c fiber.Ctx, claimed string) (string, error) {
	p, ok := auth.PrincipalFrom(c)
	if !ok || p.ID == "" {
		return "", errNoPrincipal()
	}
	if claimed != "" && claimed != p.ID {
		return "", errRequesterMismatch()
	}
	return p.ID, nil
}

// RegisterApprovalRoutesWithDeps is the F5 variant of RegisterApprovalRoutes
// that adds three concerns on top of the F4 baseline:
//
//  1. Routing — looks up the workspace's approvers via RoutingConfig and
//     attaches the lead approver to the approval record.
//  2. Notification — after a successful create, fans out an "approval.pending"
//     event through the supplied Notifier (Email + Webhook).
//  3. Idempotency — the inbound Idempotency-Key is cached against the
//     response so re-posts replay the 201.
//
// idem/notifier/routing may all be nil for dev mode (no-op side effects).
func RegisterApprovalRoutesWithDeps(api fiber.Router, store ApprovalStore, idem approval.IdempotencyStore, notifier approval.Notifier, routing *approval.RoutingConfig, ledger audit.Ledger) {
	registerMeRoute(api)
	api.Post("/approvals", func(c fiber.Ctx) error {
		req, requester, status, refusal := readApprovalRequest(c)
		if refusal != nil {
			return c.Status(status).JSON(refusal)
		}
		// Looked up after the checks above, and per caller: a key another caller
		// used must not return their approval.
		key := c.Get("Idempotency-Key")
		if key != "" {
			key = requester + "\x00" + key
		}
		if key != "" && idem != nil {
			if body, status, ok := idem.Get(c.Context(), key); ok {
				return c.Status(status).Send(body)
			}
		}
		created := false
		if claimer, ok := idem.(approval.IdempotencyClaimer); ok && key != "" {
			first, err := claimer.Begin(c.Context(), key)
			if err != nil {
				return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"error": "idempotency store unavailable"})
			}
			if !first {
				// Another gateway works on it, or has just finished.
				for range 20 {
					if body, status, ok := idem.Get(c.Context(), key); ok {
						return c.Status(status).Send(body)
					}
					time.Sleep(100 * time.Millisecond)
				}
				return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": "a request with this Idempotency-Key is in progress"})
			}
			defer func() {
				if !created {
					claimer.Abandon(context.WithoutCancel(c.Context()), key)
				}
			}()
		}
		ttl := time.Duration(req.TTLSeconds) * time.Second
		if ttl <= 0 {
			ttl = 1 * time.Hour
		}
		// F5 routing: pick the lead approver from the static config. If
		// no route is configured, fall back to "" (caller decides).
		approver := ""
		if routing != nil {
			if r := routing.Lookup(req.WorkspaceID); r != nil {
				if len(r.Approvers) > 0 {
					approver = r.Approvers[0]
				}
			}
		}
		a := capability.Approval{
			ID:          fmt.Sprintf("apr_%d", time.Now().UnixNano()),
			TaskID:      req.TaskID,
			RunID:       req.RunID,
			PrincipalID: requester,
			AuthorityChain: authorityChain(c.Context(), requester, req.WorkspaceID),
			WorkspaceID: req.WorkspaceID,
			Action:      req.Action,
			RiskClass:   req.RiskClass,
			Payload:     req.Payload,
			State:       capability.ApprovalPending,
			ExpiresAt:   time.Now().Add(ttl),
			CreatedAt:   time.Now(),
		}
		// The approval record itself has no ApproverID field (F4 added
		// "no delegation"); we carry the lead approver via the embedded
		// Payload map so the audit + notifier can read it.
		if approver != "" {
			if a.Payload == nil {
				a.Payload = map[string]any{}
			}
			a.Payload["approver"] = approver
		}
		a.EnsureBinding()
		if err := store.Create(c.Context(), a); err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		created = true
		maybeAutoApproveAndNotifyCard(c.Context(), store, ledger, &a)
		// F5: fan-out notification (non-blocking — failure is logged).
		if notifier != nil {
			evtBody, _ := json.Marshal(map[string]any{
				"approval_id":  a.ID,
				"workspace_id": a.WorkspaceID,
				"action":       a.Action,
				"risk_class":   a.RiskClass,
				"approver":     approver,
				"event":        "approval.pending",
			})
			if err := notifier.Send(c.Context(), a.WorkspaceID, "approval.pending", evtBody); err != nil {
				log.Printf("approval: notifier.Send: %v", err)
			}
		}
		body, _ := json.Marshal(a)
		if key != "" && idem != nil {
			_ = idem.Put(c.Context(), key, body, fiber.StatusCreated)
		}
		return c.Status(fiber.StatusCreated).Send(body)
	})

	// Decision endpoint mirrors F4 (no F5 additions — denial still
	// cascades to F7 NATS run.cancel via emitRunCancel).
	api.Post("/approvals/:id/decision", func(c fiber.Ctx) error {
		id := c.Params("id")
		var req DecisionRequest
		if err := json.Unmarshal(c.Body(), &req); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "bad json"})
		}
		a, err := store.Get(c.Context(), id)
		if err != nil {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": err.Error()})
		}
		before := a
		a.MarkExpiredIfDue()
		// P0-C3 fix (F5 deps variant): same authz path as the F4 baseline.
		principal, _ := auth.PrincipalFrom(c)
		if F20ApprovalDeps != nil {
			if err := F20ApprovalGuard(c.Context(), *F20ApprovalDeps, principal, a); err != nil {
				if de, ok := err.(*DecisionAuthError); ok {
					return c.Status(de.StatusCode).JSON(fiber.Map{"error": de.Message, "code": de.Code})
				}
				return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "reviewer_not_eligible"})
			}
		}
		if err := AuthorizeDecision(principal, a); err != nil {
			if de, ok := err.(*DecisionAuthError); ok {
				return c.Status(de.StatusCode).JSON(fiber.Map{
					"error": de.Message,
					"code":  de.Code,
				})
			}
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		if be := verifyDecisionBinding(a, req); be != nil {
			return c.Status(be.StatusCode).JSON(fiber.Map{"error": be.Message, "code": be.Code})
		}
		var action string
		decidedBy := principal.ID
		switch req.Decision {
		case "approve":
			if err := a.Approve(decidedBy, req.Reason, c.Context()); err != nil {
				return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": err.Error()})
			}
			action = "approval.approve"
		case "deny":
			if err := a.Deny(decidedBy, req.Reason, c.Context()); err != nil {
				return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": err.Error()})
			}
			action = "approval.deny"
		default:
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "decision must be approve|deny"})
		}
		if ok, err := commitDecision(c, store, ledger, a, before, action, decidedBy, req.OptionID); !ok {
			return err
		}
		return c.JSON(a)
	})

	// List endpoint unchanged from F4.
	api.Get("/approvals", func(c fiber.Ctx) error {
		ws := c.Query("workspace_id")
		state := capability.ApprovalState(c.Query("state"))
		items, err := store.List(c.Context(), state, ws)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"items": accessibleApprovals(c, items)})
	})
	registerGetApprovalByID(api, store)
}

// approvalListTmpl renders the /admin/approvals page using html/template
// (stdlib, no JS framework) per F4 design D3. The template is intentionally
// minimal — a single table with per-row Approve / Deny form buttons.
var approvalListTmpl = template.Must(template.New("approvals").Parse(`<!doctype html>
<html><head><title>Pending approvals</title></head>
<body>
<h1>Pending approvals</h1>
{{if not .Items}}<p>None.</p>{{else}}
<table border="1">
<tr><th>ID</th><th>State</th><th>Risk</th><th>Action</th><th>Workspace</th><th>Principal</th><th>Decision</th></tr>
{{range .Items}}
<tr>
  <td><code>{{.ID}}</code></td>
  <td>{{.State}}</td>
  <td>{{.RiskClass}}</td>
  <td>{{.Action}}</td>
  <td>{{.WorkspaceID}}</td>
  <td>{{.PrincipalID}}</td>
  <td>
    <form method="post" action="/admin/approvals/{{.ID}}/decide" style="display:inline">
      <button name="decision" value="approve">Approve</button>
    </form>
    <form method="post" action="/admin/approvals/{{.ID}}/decide" style="display:inline">
      <button name="decision" value="deny">Deny</button>
    </form>
  </td>
</tr>
{{end}}
</table>
{{end}}
</body></html>
`))

// RegisterApprovalRoutesUI attaches the /admin/approvals HTML UI on the
// supplied Fiber app. This is intentionally anonymous (no auth) per F3.5
// / F4 design D3 — internal admin only. Production deployment must be
// behind a VPN / SSO gateway.
func RegisterApprovalRoutesUI(app *fiber.App, store ApprovalStore) {
	app.Get("/admin/approvals", func(c fiber.Ctx) error {
		ws := c.Query("workspace_id")
		state := capability.ApprovalState(c.Query("state"))
		items, err := store.List(c.Context(), state, ws)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).SendString(err.Error())
		}
		c.Type("html")
		return approvalListTmpl.Execute(c, fiber.Map{"Items": items})
	})

	app.Post("/admin/approvals/:id/decide", func(c fiber.Ctx) error {
		id := c.Params("id")
		decision := c.FormValue("decision")
		reason := c.FormValue("reason")
		a, err := store.Get(c.Context(), id)
		if err != nil {
			return c.Status(fiber.StatusNotFound).SendString(err.Error())
		}
		// P0-C3 fix (UI path): same authz check; on failure redirect
		// back to the list (UI cannot render JSON error). The redirect
		// carries an error query param for human display.
		principal, _ := auth.PrincipalFrom(c)
		if F20ApprovalDeps != nil {
			if err := F20ApprovalGuard(c.Context(), *F20ApprovalDeps, principal, a); err != nil {
				return c.Redirect().To("/admin/approvals?err=reviewer_not_eligible")
			}
		}
		if err := AuthorizeDecision(principal, a); err != nil {
			if de, ok := err.(*DecisionAuthError); ok {
				return c.Redirect().To("/admin/approvals?err=" + de.Code)
			}
			return c.Redirect().To("/admin/approvals?err=unknown")
		}
		if decision == "approve" {
			_ = a.Approve(principal.ID, reason, c.Context())
		} else {
			_ = a.Deny(principal.ID, reason, c.Context())
		}
		// P1-C4: persist the UI-side decision too (fail-closed on conflict).
		if err := store.Update(c.Context(), a); err != nil {
			if errors.Is(err, approval.ErrApprovalConflict) {
				return c.Redirect().To("/admin/approvals?err=conflict")
			}
			return c.Redirect().To("/admin/approvals?err=persist")
		}
		if ApprovalCardHook != nil {
			ApprovalCardHook(c.Context(), a, "resolved")
		}
		if PermissionReplyHook != nil && strings.HasPrefix(a.Action, "acp.permission:") {
			if perr := PermissionReplyHook(c.Context(), a, decision, "", principal.ID); perr != nil {
				log.Printf("router: permission reply %s: %v", a.ID, perr)
			}
		}
		// F4 design D4: rejection propagates as run.cancel via F7 NATS subject
		// (except acp.permission:* where the daemon handles option outcome).
		if decision != "approve" && DenialStopsRun(a) {
			_ = EmitRunCancel(c.Context(), a.WorkspaceID, a.RunID)
		}
		return c.Redirect().To("/admin/approvals")
	})
}
