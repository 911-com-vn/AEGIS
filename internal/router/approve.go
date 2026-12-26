// approve.go owns the F7 NATS cancellation channel for approval rejections.
//
// Per F4 design D4, when an approval is denied, the Gateway publishes a
// run.cancel event on the F7 NATS subject aegis.v1.<workspace_id>.run.cancel
// so the node holding the run stops the agent (node-daemon/run_cancel.mjs).
// This file is the producer side.
//
// WireNATSCancel is called from cmd/gatewayd/main.go at startup. emitRunCancel
// is called from internal/router/approval.go on the deny branch. The two
// paths share one package-level natsCancelClient.
package router

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/nats-io/nats.go"
)

// NatsCancelClient is the minimal publisher surface used by emitRunCancel.
// Production wires a real *nats.Conn (see WireNATSCancel); tests inject a
// stub via EmitRunCancelWith.
type NatsCancelClient interface {
	Publish(subject string, payload []byte) error
}

// natsCancelClient is the package-level active client. If nil, emitRunCancel
// is a no-op (dev mode — useful when running gateway without NATS).
var natsCancelClient NatsCancelClient

// natsConnAdapter wraps *nats.Conn so it satisfies NatsCancelClient. We
// don't use *nats.Conn directly so the test seam doesn't have to depend on
// the nats library.
type natsConnAdapter struct {
	conn *nats.Conn
}

func (a *natsConnAdapter) Publish(subject string, payload []byte) error {
	return a.conn.Publish(subject, payload)
}

// WireNATSCancel connects to NATS at the given URL and installs the
// package client for emitRunCancel. Called from cmd/gatewayd/main.go at
// startup. On error, natsCancelClient is left unset and emitRunCancel
// stays a no-op (safe dev-mode behavior).
func WireNATSCancel(url string) error {
	// Reconnect forever: the library default gives up after 60 attempts, after
	// which no run could be cancelled until the gateway restarts.
	conn, err := nats.Connect(url, nats.MaxReconnects(-1), nats.ReconnectWait(2*time.Second))
	if err != nil {
		return err
	}
	natsCancelClient = &natsConnAdapter{conn: conn}
	return nil
}

// emitRunCancel publishes a run.cancel event to F7's NATS subject. If no
// client is wired (dev mode), the call is a no-op.
//
// It stops this run alone; EmitRunCancel also stops the runs below it.
func emitRunCancel(ctx context.Context, workspaceID, runID string) error {
	return EmitRunCancelWith(ctx, natsCancelClient, workspaceID, runID)
}

// EmitRunCancelWith is the test seam: tests pass their own NatsCancelClient.
// If c is nil, the call is a no-op (dev mode).
func EmitRunCancelWith(_ context.Context, c NatsCancelClient, workspaceID, runID string) error {
	if c == nil {
		return nil
	}
	subject := "aegis.v1." + workspaceID + ".run.cancel"
	return c.Publish(subject, []byte(runID))
}

// ResendRunCancel repeats the cancel of one run, for a node that missed it.
func ResendRunCancel(ctx context.Context, workspaceID, runID string) error {
	return emitRunCancel(ctx, workspaceID, runID)
}

// EmitTaskCancelledWith publishes task.cancelled (arch 5.2) on the workspace's
// task subject. Cancelling a task cascades run by run through
// EmitRunCancelWith; this event records the DECISION, so an observer can tell
// why a set of runs stopped instead of inferring it from their absence.
func EmitTaskCancelledWith(_ context.Context, c NatsCancelClient, workspaceID, taskID, cancelledBy string, runsKilled int) error {
	if c == nil {
		return nil
	}
	payload, err := json.Marshal(map[string]any{
		"task_id":      taskID,
		"cancelled_by": cancelledBy,
		"runs_killed":  runsKilled,
	})
	if err != nil {
		return err
	}
	subject := "aegis.v1." + workspaceID + ".task." + taskID + ".cancelled"
	return c.Publish(subject, payload)
}

// EmitTaskCancelled publishes on the package NATS client (wired by
// WireNATSCancel). A no-op when no client is wired, as in dev.
func EmitTaskCancelled(ctx context.Context, workspaceID, taskID, cancelledBy string, runsKilled int) error {
	return EmitTaskCancelledWith(ctx, natsCancelClient, workspaceID, taskID, cancelledBy, runsKilled)
}

// EmitRunCancel publishes a run.cancel on the package's NATS client
// (wired by WireNATSCancel). P1-F5 uses this from the F5 escalation
// worker: when an approval transitions to StageAutoDeny (24h
// no-decision), the worker publishes here so the F7 interceptor
// stops the running agent. If no NATS client is wired (dev mode),
// the call is a no-op.
//
// The runs below runID are stopped too, see WireRunCancelCascade.
func EmitRunCancel(ctx context.Context, workspaceID, runID string) error {
	cancelCascade.dropQueued(runID)
	return errors.Join(emitRunCancel(ctx, workspaceID, runID), StopChildRuns(ctx, runID))
}

// EmitRunInterruptWith publishes a run.interrupt signal (soft SIGINT, does
// NOT latch the run as CANCELLED) onto NATS. No-op when c is nil.
func EmitRunInterruptWith(_ context.Context, c NatsCancelClient, workspaceID, runID string) error {
	if c == nil {
		return nil
	}
	subject := "aegis.v1." + workspaceID + ".run.interrupt"
	return c.Publish(subject, []byte(runID))
}

// EmitRunInterrupt publishes a run.interrupt on the package's NATS client.
func EmitRunInterrupt(ctx context.Context, workspaceID, runID string) error {
	return EmitRunInterruptWith(ctx, natsCancelClient, workspaceID, runID)
}

// PublishPermissionReplyWith publishes an ACP onPermission decision reply onto
// replySubject (F17-Δ3 / Δ4 #6 §4.3). No-op when c is nil.
func PublishPermissionReplyWith(_ context.Context, c NatsCancelClient, replySubject, requestID, approvalID, decision, optionID, decidedBy string) error {
	if c == nil || replySubject == "" {
		return nil
	}
	payload, err := json.Marshal(map[string]any{
		"request_id":  requestID,
		"approval_id": approvalID,
		"decision":    decision,
		"option_id":   optionID,
		"decided_by":  decidedBy,
	})
	if err != nil {
		return err
	}
	return c.Publish(replySubject, payload)
}

// PublishPermissionReply publishes on the package NATS client wired by WireNATSCancel.
func PublishPermissionReply(ctx context.Context, replySubject, requestID, approvalID, decision, optionID, decidedBy string) error {
	return PublishPermissionReplyWith(ctx, natsCancelClient, replySubject, requestID, approvalID, decision, optionID, decidedBy)
}
