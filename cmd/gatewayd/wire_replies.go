package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/jackc/pgx/v5/pgxpool"
)

// replyWindow is how far back the relay looks for events without a reply, so a
// restart or an outage loses nothing that recent.
const replyWindow = "24 hours"

// replyRelay answers the source of a webhook-created work item (F19). It reads
// the event log instead of hooking the state machine, so a failure here can
// never affect a work item.
type replyRelay struct {
	pool   *pgxpool.Pool
	sink   *integration.Sink
	fanout *integration.ReplyFanout
}

func newReplyRelay(pool *pgxpool.Pool, registry *integration.Registry, deliveries integration.DeliveryStore,
	admission *integration.Admission) *replyRelay {
	fanout := &integration.ReplyFanout{
		Store: integration.NewPostgresReplyStore(pool), Registry: registry, Admission: admission,
	}
	return &replyRelay{pool: pool, fanout: fanout, sink: &integration.Sink{Fanout: fanout, Deliveries: deliveries}}
}

func (r *replyRelay) run(ctx context.Context) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if err := r.collect(ctx); err != nil {
			log.Printf("gatewayd: F19 reply collect: %v", err)
		}
		if _, err := r.fanout.DispatchPending(ctx, 50); err != nil {
			log.Printf("gatewayd: F19 reply dispatch: %v", err)
		}
	}
}

type replyEvent struct {
	workItemID, workspaceID, factoryID, title, typ string
	seq                                            int64
	payload, sourceRef, result                     map[string]any
	question, stage                                string
}

// collect queues one reply for each reportable event that has none yet.
func (r *replyRelay) collect(ctx context.Context) error {
	rows, err := r.pool.Query(ctx, `
		SELECT e.work_item_id, e.seq, e.type, e.payload, w.workspace_id, w.factory_id, w.title,
		       w.source_ref, w.result, COALESCE(m.body, ''), COALESCE(sr.stage, '')
		FROM work_item_events e
		JOIN work_items w ON w.id = e.work_item_id
		JOIN integration_deliveries d ON d.id = w.source_ref->>'delivery_id'
		LEFT JOIN work_item_messages m ON e.type = 'work_item.message' AND m.id::text = e.payload->>'message_id'
		LEFT JOIN stage_runs sr ON sr.id = e.stage_run_id
		WHERE e.occurred_at > NOW() - $1::interval
		  AND d.signature_ok AND d.process_status <> 'rejected'
		  AND (e.type IN ('work_item.created','stage.completed','gate.opened','work_item.completed')
		    OR (e.type = 'work_item.message' AND e.payload->>'message_kind' = 'question')
		    OR (e.type = 'work_item.transition' AND e.payload->>'to_state' IN ('failed','blocked','cancelled')))
		  AND NOT EXISTS (SELECT 1 FROM integration_replies p
		    WHERE p.work_item_id = e.work_item_id AND p.dedupe_key LIKE 'wi:' || e.work_item_id || ':' || e.seq || ':%')
		ORDER BY e.occurred_at, e.seq`, replyWindow)
	if err != nil {
		return err
	}
	var events []replyEvent
	for rows.Next() {
		var ev replyEvent
		var payload, sourceRef, result []byte
		if err := rows.Scan(&ev.workItemID, &ev.seq, &ev.typ, &payload, &ev.workspaceID, &ev.factoryID,
			&ev.title, &sourceRef, &result, &ev.question, &ev.stage); err != nil {
			rows.Close()
			return err
		}
		_ = json.Unmarshal(payload, &ev.payload)
		_ = json.Unmarshal(sourceRef, &ev.sourceRef)
		_ = json.Unmarshal(result, &ev.result)
		events = append(events, ev)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, ev := range events {
		kind, body := replyFor(ev)
		if err := r.sink.Send(ctx, workitem.Reply{
			WorkItemID: ev.workItemID, SourceRef: ev.sourceRef, Kind: kind, Body: body,
			Refs: map[string]any{"workspace_id": ev.workspaceID, "factory_id": ev.factoryID, "event_seq": ev.seq},
		}); err != nil {
			log.Printf("gatewayd: F19 reply %s#%d: %v", ev.workItemID, ev.seq, err)
		}
	}
	return nil
}

// replyFor words the comment for one event. Agent output is never included:
// the thread may be readable by people outside the workspace.
func replyFor(ev replyEvent) (kind, body string) {
	text := func(m map[string]any, key string) string {
		s, _ := m[key].(string)
		return s
	}
	switch ev.typ {
	case "work_item.created":
		return integration.ReplyAck, fmt.Sprintf("AEGIS picked this up as work item `%s`.", ev.workItemID)
	case "stage.completed":
		return integration.ReplyProgress, fmt.Sprintf("Stage `%s` finished.", ev.stage)
	case "gate.opened":
		return integration.ReplyQuestion, fmt.Sprintf("Work item `%s` is waiting for approval in AEGIS.", ev.workItemID)
	case "work_item.message":
		return integration.ReplyQuestion, strings.TrimSpace("AEGIS needs an answer: " + ev.question)
	case "work_item.completed":
		body = fmt.Sprintf("Work item `%s` is done.", ev.workItemID)
		if pr := text(ev.result, "pr_url"); pr != "" {
			body += " Pull request: " + pr
		}
		return integration.ReplyResult, body
	}
	state := text(ev.payload, "to_state")
	if state == workitem.StateCancelled {
		return integration.ReplyResult, fmt.Sprintf("Work item `%s` was cancelled.", ev.workItemID)
	}
	return integration.ReplyError, fmt.Sprintf("Work item `%s` is %s (%s).", ev.workItemID, state, text(ev.payload, "reason"))
}

// loopbackAPIBase accepts an override of the provider API roots only when it
// points at this machine (tests), because replies carry the provider token.
func loopbackAPIBase(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && ip.IsLoopback() {
		return strings.TrimRight(raw, "/")
	}
	return ""
}
