package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"log"
	"net/url"
	"os"
	"strings"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/router"
	"github.com/hibiken/asynq"
)

// runTokenKey reads AEGIS_RUN_TOKEN_KEY. Without a usable one the key lasts as
// long as this process: agents running across a restart lose the MCP tools.
func runTokenKey() []byte {
	if raw := strings.TrimSpace(os.Getenv("AEGIS_RUN_TOKEN_KEY")); len(raw) >= 32 {
		return []byte(raw)
	} else if raw != "" {
		log.Printf("gatewayd: WARNING AEGIS_RUN_TOKEN_KEY is shorter than 32 characters - ignored")
	}
	key := make([]byte, 32)
	_, _ = rand.Read(key) // never fails
	return key
}

// mcpURL is AEGIS_MCP_URL, the gateway's POST /mcp as agents reach it from
// where they run. Without it agents get no gateway tools.
func mcpURL() string {
	raw := strings.TrimSpace(os.Getenv("AEGIS_MCP_URL"))
	if raw == "" {
		return ""
	}
	if u, err := url.Parse(raw); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		log.Printf("gatewayd: WARNING AEGIS_MCP_URL is not an http(s) URL - agents get no gateway tools")
		return ""
	}
	return raw
}

// withRunTokens gives each task its run token as it leaves for a node.
func withRunTokens(inner queue.DispatchPublisher, tokens *router.RunTokens, runs cluster.RunStore, mcpURL string) queue.DispatchPublisher {
	return runTokenPublisher{inner: inner, tokens: tokens, runs: runs, mcpURL: mcpURL}
}

type runTokenPublisher struct {
	inner  queue.DispatchPublisher
	tokens *router.RunTokens
	runs   cluster.RunStore
	mcpURL string
}

func (p runTokenPublisher) PublishDispatch(ctx context.Context, nodeID string, t queue.DispatchTask) error {
	// The queue's own check sees only the agent, not who started its tree.
	if line, _ := cluster.Lineage(p.runs, t.RunID); len(line) > 1 && router.IsPrincipalSuspended(line[len(line)-1].StartedBy) {
		return fmt.Errorf("%w: %w", asynq.SkipRetry, queue.ErrPrincipalSuspended)
	}
	// A brokered sandbox may reach nothing but its broker.
	if p.mcpURL != "" && !t.EgressBroker {
		if tok, err := p.tokens.Issue(t.RunID); err == nil {
			t.MCPURL, t.RunToken = p.mcpURL, tok
		} else {
			log.Printf("gatewayd: run %s gets no gateway tools: its starter or workspace is unknown", t.RunID)
		}
	}
	return p.inner.PublishDispatch(ctx, nodeID, t)
}
