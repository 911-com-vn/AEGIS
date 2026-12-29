// Package router - F16 Work Item HTTP routes (design §7).
// Mounted behind auth + audit group (R1), workspace-scoped (404 on no access).
package router

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/gofiber/fiber/v3"
)

func RegisterWorkItemRoutes(g fiber.Router, svc *workitem.Service, runs cluster.RunStore) {
	if g == nil || svc == nil {
		return
	}
	h := factoryHandler

	g.Post("/factories/:id/work-items", authz.RequireScope(authz.ScopeWorkItemWrite), h(func(c fiber.Ctx) error { return wiCreate(c, svc) }))
	g.Get("/factories/:id/work-items", authz.RequireScope(authz.ScopeWorkItemRead), h(func(c fiber.Ctx) error { return wiList(c, svc) }))
	g.Get("/work-items/:id", authz.RequireScope(authz.ScopeWorkItemRead), h(func(c fiber.Ctx) error { return wiGet(c, svc) }))
	g.Get("/work-items/:id/events", authz.RequireScope(authz.ScopeWorkItemRead), h(func(c fiber.Ctx) error { return wiEvents(c, svc) }))
	g.Get("/work-items/:id/messages", authz.RequireScope(authz.ScopeWorkItemRead), h(func(c fiber.Ctx) error { return wiMessages(c, svc) }))
	g.Post("/work-items/:id/followups", authz.RequireScope(authz.ScopeWorkItemWrite), h(func(c fiber.Ctx) error { return wiFollowup(c, svc) }))
	g.Post("/work-items/:id/cancel", authz.RequireScope(authz.ScopeWorkItemWrite), h(func(c fiber.Ctx) error { return wiCancel(c, svc, runs) }))
}

func wiError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, workitem.ErrNotFound):
		return factoryHTTPError{http.StatusNotFound, "work_item_not_found"}
	case errors.Is(err, workitem.ErrFactoryNotFound):
		return factoryHTTPError{http.StatusNotFound, "factory_not_found"}
	case errors.Is(err, workitem.ErrInvalidRequest):
		return factoryHTTPError{http.StatusBadRequest, "invalid_request"}
	case errors.Is(err, workitem.ErrBudgetRequired):
		return factoryHTTPError{http.StatusBadRequest, "budget_required"}
	case errors.Is(err, workitem.ErrBudgetNotIncrease):
		return factoryHTTPError{http.StatusUnprocessableEntity, "budget_not_increase"}
	case errors.Is(err, workitem.ErrSnapshotMismatch):
		return factoryHTTPError{http.StatusUnprocessableEntity, "definition_snapshot_mismatch"}
	case errors.Is(err, workitem.ErrUnknownStage):
		return factoryHTTPError{http.StatusUnprocessableEntity, "unknown_stage"}
	case errors.Is(err, workitem.ErrBlueprintInvalid):
		return factoryHTTPError{http.StatusUnprocessableEntity, "blueprint_invalid"}
	case errors.Is(err, workitem.ErrTicketContractInvalid):
		return factoryHTTPError{http.StatusUnprocessableEntity, "ticket_contract_invalid"}
	case errors.Is(err, workitem.ErrWorkItemClosed):
		return factoryHTTPError{http.StatusConflict, "work_item_closed"}
	case errors.Is(err, workitem.ErrWorkItemTerminal):
		return factoryHTTPError{http.StatusConflict, "work_item_terminal"}
	case errors.Is(err, workitem.ErrWorkItemBusy):
		return factoryHTTPError{http.StatusConflict, "work_item_busy"}
	case errors.Is(err, workitem.ErrGatePending):
		return factoryHTTPError{http.StatusConflict, "gate_pending"}
	default:
		return err
	}
}

func wiPrincipal(c fiber.Ctx) (auth.Principal, error) {
	p, ok := auth.PrincipalFrom(c)
	if !ok {
		return auth.Principal{}, factoryHTTPError{http.StatusUnauthorized, "unauthorized"}
	}
	return p, nil
}

func wiDecode(c fiber.Ctx, dst any) error {
	if len(c.Body()) > 128<<10 {
		return factoryHTTPError{http.StatusRequestEntityTooLarge, "invalid_request"}
	}
	if err := json.Unmarshal(c.Body(), dst); err != nil {
		return factoryHTTPError{http.StatusBadRequest, "invalid_request"}
	}
	return nil
}

func wiIntQuery(c fiber.Ctx, key string, def, max int) int {
	raw := c.Query(key)
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return def
	}
	if n > max {
		return max
	}
	return n
}

func wiLoad(c fiber.Ctx, svc *workitem.Service, id string, p auth.Principal) (workitem.WorkItem, error) {
	wi, err := svc.Get(c.Context(), id)
	if err != nil || !p.HasWorkspaceAccess(wi.WorkspaceID) {
		return workitem.WorkItem{}, factoryHTTPError{http.StatusNotFound, "work_item_not_found"}
	}
	c.Locals("audit.workspace_id", wi.WorkspaceID)
	return wi, nil
}

func wiCreate(c fiber.Ctx, svc *workitem.Service) error {
	p, err := wiPrincipal(c)
	if err != nil {
		return err
	}
	var req workitem.CreateInput
	if err := wiDecode(c, &req); err != nil {
		return err
	}
	key := strings.TrimSpace(c.Get("Idempotency-Key"))
	if key != "" && req.IdempotencyKey != "" && key != req.IdempotencyKey {
		return wiError(workitem.ErrInvalidRequest)
	}
	if key != "" {
		req.IdempotencyKey = key
	}
	pathFactoryID := c.Params("id")
	if req.FactoryID == "" {
		req.FactoryID = pathFactoryID
	} else if req.FactoryID != pathFactoryID {
		return wiError(workitem.ErrInvalidRequest)
	}
	fac, err := svc.GetFactory(c.Context(), req.FactoryID)
	if err != nil || !p.HasWorkspaceAccess(fac.WorkspaceID) {
		return wiError(workitem.ErrFactoryNotFound)
	}
	c.Locals("audit.workspace_id", fac.WorkspaceID)
	req.WorkspaceID = fac.WorkspaceID
	req.CreatedBy = p.ID
	req.ActorType = string(p.Kind)
	// F19-F1: HTTP callers may never forge external webhook/provider sources or
	// reply targets via source/source_ref.
	req.Source = "api"
	req.SourceRef = nil
	req.VerifiedDelivery = false
	wi, replay, err := svc.Create(c.Context(), req)
	if err != nil {
		return wiError(err)
	}
	resp := fiber.Map{
		"id": wi.ID, "factory_id": wi.FactoryID, "workspace_id": wi.WorkspaceID,
		"definition_snapshot_id": wi.DefinitionSnapshotID, "state": wi.State,
		"current_stage": wi.CurrentStage, "source": wi.Source,
		"budget_task_id": wi.BudgetTaskID, "budget_limit_tenths": wi.BudgetLimitTenths,
		"created_at": wi.CreatedAt,
	}
	if replay {
		resp["idempotent_replay"] = true
		return c.JSON(resp)
	}
	return c.Status(http.StatusCreated).JSON(resp)
}

func wiList(c fiber.Ctx, svc *workitem.Service) error {
	p, err := wiPrincipal(c)
	if err != nil {
		return err
	}
	fac, err := svc.GetFactory(c.Context(), c.Params("id"))
	if err != nil || !p.HasWorkspaceAccess(fac.WorkspaceID) {
		return wiError(workitem.ErrFactoryNotFound)
	}
	items, next, err := svc.List(c.Context(), fac.ID, c.Query("state"), c.Query("source"), c.Query("cursor"), wiIntQuery(c, "limit", 50, 200))
	if err != nil {
		return wiError(err)
	}
	out := make([]fiber.Map, 0, len(items))
	for _, wi := range items {
		out = append(out, fiber.Map{
			"id": wi.ID, "title": wi.Title, "state": wi.State, "current_stage": wi.CurrentStage,
			"source": wi.Source, "definition_snapshot_id": wi.DefinitionSnapshotID,
			"created_at": wi.CreatedAt, "updated_at": wi.UpdatedAt,
		})
	}
	resp := fiber.Map{"items": out}
	if next != "" {
		resp["next_cursor"] = next
	}
	return c.JSON(resp)
}

func wiGet(c fiber.Ctx, svc *workitem.Service) error {
	p, err := wiPrincipal(c)
	if err != nil {
		return err
	}
	wi, err := wiLoad(c, svc, c.Params("id"), p)
	if err != nil {
		return err
	}
	openGates, _ := svc.Store().OpenGates(c.Context(), wi.ID)
	active, _ := svc.Store().ActiveStageRun(c.Context(), wi.ID)
	events, lastSeq, _ := svc.Events(c.Context(), wi.ID, 0, 1, "")
	resp := fiber.Map{
		"id": wi.ID, "factory_id": wi.FactoryID, "workspace_id": wi.WorkspaceID,
		"definition_snapshot_id": wi.DefinitionSnapshotID, "source": wi.Source,
		"source_ref": wi.SourceRef, "title": wi.Title, "body": wi.Body, "state": wi.State,
		"current_stage": wi.CurrentStage, "current_scope": wi.CurrentScope,
		"state_version": wi.StateVersion, "budget_task_id": wi.BudgetTaskID,
		"budget_limit_tenths": wi.BudgetLimitTenths, "result": wi.Result,
		"created_by": wi.CreatedBy, "created_at": wi.CreatedAt,
		"updated_at": wi.UpdatedAt, "terminal_at": wi.TerminalAt,
		"active_stage_run": active, "open_gates": openGates, "last_event_seq": lastSeq,
	}
	_ = events
	return c.JSON(resp)
}

func wiEvents(c fiber.Ctx, svc *workitem.Service) error {
	p, err := wiPrincipal(c)
	if err != nil {
		return err
	}
	wi, err := wiLoad(c, svc, c.Params("id"), p)
	if err != nil {
		return err
	}
	items, lastSeq, err := svc.Events(c.Context(), wi.ID, int64(wiIntQuery(c, "after_seq", 0, 1<<30)), wiIntQuery(c, "limit", 200, 500), c.Query("type"))
	if err != nil {
		return wiError(err)
	}
	out := make([]fiber.Map, 0, len(items))
	for _, ev := range items {
		m := fiber.Map{
			"seq": ev.Seq, "type": ev.Type, "actor_type": ev.ActorType, "actor_id": ev.ActorID,
			"stage_run_id": ev.StageRunID, "gate_id": ev.GateID, "decision_id": ev.DecisionID,
			"occurred_at": ev.OccurredAt, "payload": ev.Payload,
		}
		if ev.DecisionID != "" {
			if d, derr := svc.Store().GetEvidence(c.Context(), ev.DecisionID); derr == nil {
				m["decision"] = d
			}
		}
		out = append(out, m)
	}
	return c.JSON(fiber.Map{"items": out, "last_seq": lastSeq})
}

func wiMessages(c fiber.Ctx, svc *workitem.Service) error {
	p, err := wiPrincipal(c)
	if err != nil {
		return err
	}
	wi, err := wiLoad(c, svc, c.Params("id"), p)
	if err != nil {
		return err
	}
	items, err := svc.Messages(c.Context(), wi.ID, int64(wiIntQuery(c, "after_id", 0, 1<<30)), wiIntQuery(c, "limit", 100, 500))
	if err != nil {
		return wiError(err)
	}
	var next string
	if len(items) > 0 {
		next = strconv.FormatInt(items[len(items)-1].ID, 10)
	}
	return c.JSON(fiber.Map{"items": items, "next_cursor": next})
}

func wiFollowup(c fiber.Ctx, svc *workitem.Service) error {
	p, err := wiPrincipal(c)
	if err != nil {
		return err
	}
	if _, err := wiLoad(c, svc, c.Params("id"), p); err != nil {
		return err
	}
	var req struct {
		Body             string  `json:"body"`
		ReplyToMessageID string  `json:"reply_to_message_id"`
		BudgetUSD        float64 `json:"budget_usd"`
	}
	if err := wiDecode(c, &req); err != nil {
		return err
	}
	if p.ServiceAccountID != "" && req.BudgetUSD != 0 {
		return factoryHTTPError{http.StatusForbidden, "service_account_cannot_raise_budget"}
	}
	msg, wi, err := svc.Followup(c.Context(), c.Params("id"), req.Body, req.ReplyToMessageID, req.BudgetUSD, string(p.Kind), p.ID)
	if err != nil {
		return wiError(err)
	}
	events, lastSeq, _ := svc.Events(c.Context(), wi.ID, 0, 1, "")
	_ = events
	return c.Status(http.StatusAccepted).JSON(fiber.Map{
		"accepted": true, "work_item_id": wi.ID, "state": wi.State,
		"message_id": msg.ID, "event_seq": lastSeq,
	})
}

func wiCancel(c fiber.Ctx, svc *workitem.Service, store cluster.RunStore) error {
	p, err := wiPrincipal(c)
	if err != nil {
		return err
	}
	if _, err := wiLoad(c, svc, c.Params("id"), p); err != nil {
		return err
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if len(c.Body()) > 0 {
		if err := wiDecode(c, &req); err != nil {
			return err
		}
	}
	wi, runs, gates, err := svc.Cancel(c.Context(), c.Params("id"), req.Reason, p.ID)
	if err != nil {
		return wiError(err)
	}
	// The work item is already cancelled, so a delivery failure is reported
	// next to the result rather than undoing it.
	undelivered := []string{}
	for _, runID := range runs {
		if store != nil {
			store.SetRecord(cluster.RunRecord{RunID: runID, WorkspaceID: wi.WorkspaceID, Status: cluster.RunCancelled})
		}
		if err := EmitRunCancel(c.Context(), wi.WorkspaceID, runID); err != nil {
			log.Printf("router: work item %s run.cancel for %s failed: %v", wi.ID, runID, err)
			undelivered = append(undelivered, runID)
		}
	}
	return c.JSON(fiber.Map{
		"id": wi.ID, "state": wi.State, "cancelled_at": wi.TerminalAt,
		"runs_cancelled": runs, "gates_cancelled": gates,
		"runs_undelivered": undelivered,
	})
}
