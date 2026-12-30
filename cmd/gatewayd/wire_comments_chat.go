package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type pgArtifactWorkspaceLookup struct{ pool *pgxpool.Pool }

func (l pgArtifactWorkspaceLookup) ArtifactWorkspace(ctx context.Context, artifactID string) (string, bool, error) {
	var ws string
	err := l.pool.QueryRow(ctx, `SELECT workspace_id FROM artifacts WHERE id = $1`, artifactID).Scan(&ws)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return ws, true, nil
}

func newChatRunID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "run_chat_" + hex.EncodeToString(b[:])
}

// registerCommentsAndChatRoutes mounts inline artifact passage comments and
// persistent PostgreSQL-backed standing Agent Chat -> Work Item handoff
// endpoints (Paperclip Wave 5), wired to dispatch live agent replies over the
// existing queue.Enqueuer path.
func registerCommentsAndChatRoutes(
	api fiber.Router,
	wiSvc *workitem.Service,
	factories router.SkillFactoryLookup,
	pool *pgxpool.Pool,
	ledger audit.Ledger,
	enq queue.Enqueuer,
	runStore cluster.RunStore,
) {
	if api == nil {
		return
	}
	var store router.CollabStore
	if pool != nil {
		store = router.NewPGCommentsAndChatStore(pool)
	} else {
		store = router.NewCommentsAndChatStore()
	}
	var handoff router.ChatHandoffFunc
	if wiSvc != nil {
		handoff = func(ctx context.Context, thread router.AgentChatThread, transcript string, actor auth.Principal) (string, error) {
			wi, _, err := wiSvc.Create(ctx, workitem.CreateInput{
				FactoryID: thread.FactoryID,
				Title:     thread.Title,
				Body:      transcript,
				BudgetUSD: 5.0,
				CreatedBy: actor.ID,
			})
			if err != nil {
				return "", err
			}
			return wi.ID, nil
		}
	}
	var responder router.ChatResponderFunc
	if enq != nil && runStore != nil {
		responder = func(ctx context.Context, thread router.AgentChatThread, history []router.AgentChatMessage, latest router.AgentChatMessage, actor auth.Principal) (string, string, error) {
			runID := newChatRunID()
			engine := strings.TrimSpace(os.Getenv("AEGIS_CHAT_ENGINE"))
			if engine == "" {
				engine = "claude"
			}
			var pb strings.Builder
			fmt.Fprintf(&pb, "You are @%s in AEGIS Agent Chat (Factory: %s, Thread: %s).\n", thread.WorkerName, thread.FactoryID, thread.Title)
			pb.WriteString("Answer the user concisely in the same language. Do NOT modify files unless explicitly asked — this is a 1-1 planning/triage conversation before handing off to a Work Item.\n\n")
			start := 0
			if len(history) > 12 {
				start = len(history) - 12
			}
			for _, m := range history[start:] {
				fmt.Fprintf(&pb, "[%s (%s)]: %s\n", m.AuthorID, m.AuthorKind, m.Body)
			}
			prompt := pb.String()
			now := time.Now().UTC()
			preview := latest.Body
			if len(preview) > 140 {
				preview = preview[:140]
			}
			runStore.SetRecord(cluster.RunRecord{
				RunID:         runID,
				WorkspaceID:   thread.WorkspaceID,
				Lane:          "fast",
				Engine:        engine,
				Status:        "QUEUED",
				PromptPreview: "[chat] " + preview,
				StartedBy:     actor.ID,
				CreatedAt:     now,
				UpdatedAt:     now,
			})
			task := queue.DispatchTask{
				WorkspaceID: thread.WorkspaceID,
				PrincipalID: actor.ID,
				TaskID:      "chat_" + thread.ID,
				TenantID:    thread.WorkspaceID,
				RunID:       runID,
				Lane:        "fast",
				Engine:      engine,
				Prompt:      prompt,
				Profile:     "readonly",
				Context: map[string]any{
					"mode":        "agent_chat",
					"thread_id":   thread.ID,
					"factory_id":  thread.FactoryID,
					"worker_name": thread.WorkerName,
				},
			}
			if _, err := enq.Enqueue(ctx, task); err != nil {
				runStore.Set(runID, "FAILED")
				return "", "", err
			}
			go waitForChatReply(pool, runStore, store, thread, runID)
			return runID, "", nil
		}
	}
	var artLookup router.ArtifactWorkspaceLookup
	if pool != nil {
		artLookup = pgArtifactWorkspaceLookup{pool: pool}
	}
	router.RegisterArtifactCommentsAndChatRoutesFull(api, store, handoff, responder, factories, artLookup, ledger)
}

// waitForChatReply polls run_state and run_events until the dispatched chat run
// completes (up to 3 minutes), then appends the agent's reply message into the
// thread so the UI picks it up automatically.
func waitForChatReply(pool *pgxpool.Pool, runStore cluster.RunStore, store router.CollabStore, thread router.AgentChatThread, runID string) {
	deadline := time.Now().Add(3 * time.Minute)
	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()
	for time.Now().Before(deadline) {
		<-ticker.C
		rec, ok := runStore.Record(runID)
		if !ok {
			continue
		}
		switch rec.Status {
		case "COMPLETED", "DONE":
			reply := readChatRunOutput(pool, runID)
			if strings.TrimSpace(reply) == "" {
				reply = "(Agent đã hoàn tất phản hồi nhưng không xuất nội dung văn bản.)"
			}
			store.AppendMessage(router.AgentChatMessage{
				ThreadID:   thread.ID,
				AuthorID:   thread.WorkerName,
				AuthorKind: "agent",
				Body:       strings.TrimSpace(reply),
				RunID:      runID,
			})
			return
		case "FAILED", "ERROR", "CANCELLED", "ORPHANED":
			reply := readChatRunFailure(pool, runID, rec.Status)
			store.AppendMessage(router.AgentChatMessage{
				ThreadID:   thread.ID,
				AuthorID:   thread.WorkerName,
				AuthorKind: "agent",
				Body:       reply,
				RunID:      runID,
			})
			return
		}
	}
	store.AppendMessage(router.AgentChatMessage{
		ThreadID:   thread.ID,
		AuthorID:   thread.WorkerName,
		AuthorKind: "agent",
		Body:       fmt.Sprintf("Phản hồi quá thời gian chờ (run `%s`). Hãy kiểm tra màn hình Runs để xem chi tiết.", runID),
		RunID:      runID,
	})
}

func readChatRunOutput(pool *pgxpool.Pool, runID string) string {
	if pool == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var stdout string
	_ = pool.QueryRow(ctx, `
		SELECT text FROM run_events
		WHERE run_id = $1 AND type = 'stdout' AND text <> ''
		ORDER BY seq DESC, id DESC LIMIT 1`, runID).Scan(&stdout)
	if strings.TrimSpace(stdout) != "" {
		return stdout
	}
	rows, err := pool.Query(ctx, `
		SELECT text FROM run_events
		WHERE run_id = $1 AND type = 'run.output.delta'
		ORDER BY seq ASC, id ASC`, runID)
	if err != nil {
		log.Printf("agent_chat: read output delta %s: %v", runID, err)
		return ""
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var chunk string
		if err := rows.Scan(&chunk); err == nil {
			b.WriteString(chunk)
		}
	}
	return b.String()
}

func readChatRunFailure(pool *pgxpool.Pool, runID, status string) string {
	if pool != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var msg string
		_ = pool.QueryRow(ctx, `
			SELECT text FROM run_events
			WHERE run_id = $1 AND type IN ('failed', 'error') AND text <> ''
			ORDER BY seq DESC, id DESC LIMIT 1`, runID).Scan(&msg)
		if strings.TrimSpace(msg) != "" {
			return fmt.Sprintf("Run `%s` kết thúc với trạng thái %s: %s", runID, status, strings.TrimSpace(msg))
		}
	}
	return fmt.Sprintf("Run `%s` kết thúc với trạng thái %s.", runID, status)
}
