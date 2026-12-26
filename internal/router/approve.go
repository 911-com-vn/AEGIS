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

	"github.com/aegis/aegis/internal/natsconn"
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

// WireNATSCancel installs the package client for emitRunCancel. Called from
// cmd/gatewayd/main.go at startup. NATS may still be down: cancels are then
// delivered once it is up. On error, which means a bad URL, natsCancelClient is
// left unset and emitRunCancel stays a no-op.
func WireNATSCancel(url string) error {
	conn, err := natsconn.Connect(url, "cancel")
	if err != nil {
		return err
	}
	adapter := &natsConnAdapter{conn: conn}
	natsCancelClient = adapter
	requestRunInterrupt = adapter.interrupt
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

// interruptAnswerWait covers a `docker exec` on a busy node.
const interruptAnswerWait = 10 * time.Second

var (
	errInterruptUnwired  = errors.New("no NATS connection")
	errInterruptNoAnswer = errors.New("no node answered")
)

// requestRunInterrupt asks the node that holds a run to interrupt its agent, as
// Ctrl-C does, and reports whether it did. WireNATSCancel sets it.
var requestRunInterrupt = func(context.Context, string, string) (bool, error) {
	return false, errInterruptUnwired
}

func (a *natsConnAdapter) interrupt(ctx context.Context, workspaceID, runID string) (bool, error) {
	// The reply address travels in the payload, not as the reply subject:
	// JetStream records run subjects and would answer in place of the node.
	inbox := a.conn.NewInbox()
	sub, err := a.conn.SubscribeSync(inbox)
	if err != nil {
		return false, err
	}
	defer func() { _ = sub.Unsubscribe() }()
	payload, err := json.Marshal(map[string]string{"interrupt": runID, "reply_to": inbox})
	if err != nil {
		return false, err
	}
	if !a.conn.IsConnected() {
		// Do not queue it: it must not stop an agent minutes later.
		return false, errInterruptUnwired
	}
	if err := a.conn.Publish("aegis.v1."+workspaceID+".run.interrupt", payload); err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, interruptAnswerWait)
	defer cancel()
	msg, err := sub.NextMsgWithContext(ctx)
	if err != nil {
		return false, errInterruptNoAnswer
	}
	return string(msg.Data) == "interrupted", nil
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
