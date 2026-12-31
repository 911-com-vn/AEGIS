package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/decision"
	"github.com/nats-io/nats.go"
)

const (
	// DefaultDecisionMaxCallsPerRun bounds Decision 2 proxy invocations per run.
	DefaultDecisionMaxCallsPerRun = 20
	// DefaultDecisionMaxTokensPerRun bounds total Decision 2 input tokens per run (<$0.05).
	DefaultDecisionMaxTokensPerRun int64 = 500_000
	// DecisionProxyNATSSubject is the universal request-reply subject used by node-daemon.
	// Deliberately uses ".decision." (outside JetStream AEGIS_RUN_EVENTS "aegis.v1.*.run.>")
	// so JetStream PubAck never intercepts synchronous NATS request-reply RPCs.
	// Format: aegis.v1.<workspace_id>.decision.<run_id>.eval
	DecisionProxyNATSSubject = "aegis.v1.*.decision.*.eval"
	// DecisionProxyNATSQueue balances requests across multi-gateway deployments.
	DecisionProxyNATSQueue = "aegis-decision-proxy"

	maxTrackedRuns = 4096
)

var (
	ErrDecisionOpUnknown     = errors.New("decision_proxy: unknown operation")
	ErrDecisionQuotaExceeded = errors.New("decision_proxy: per-run quota exceeded")
	ErrDecisionRunInvalid    = errors.New("decision_proxy: run not found or workspace mismatch")
)

type runDecisionUsage struct {
	calls  atomic.Int64
	tokens atomic.Int64
}

// DecisionProxyConfig configures the zero-secrets Gateway Decision Proxy used
// by both NATS RPC (node-daemon / ACP middleware) and Gateway MCP tools.
type DecisionProxyConfig struct {
	Client          *decision.Client
	Runs            cluster.RunStore
	IsSovereign     func(workspaceID string) bool
	MaxCallsPerRun  int
	MaxTokensPerRun int64
}

// DecisionProxy enforces authoritative sovereign workspace isolation, run
// ownership, per-run rate/token caps, and allowlisted typed operations.
type DecisionProxy struct {
	client          *decision.Client
	runs            cluster.RunStore
	isSovereign     func(workspaceID string) bool
	maxCallsPerRun  int
	maxTokensPerRun int64

	usageMu    sync.Mutex
	usageByRun map[string]*runDecisionUsage
}

// NewDecisionProxy builds a DecisionProxy with safe defaults from env.
func NewDecisionProxy(cfg DecisionProxyConfig) *DecisionProxy {
	maxCalls := cfg.MaxCallsPerRun
	if maxCalls <= 0 {
		maxCalls = DefaultDecisionMaxCallsPerRun
		if v := strings.TrimSpace(os.Getenv("AEGIS_DECISION_MAX_CALLS_PER_RUN")); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 200 {
				maxCalls = n
			}
		}
	}
	maxTokens := cfg.MaxTokensPerRun
	if maxTokens <= 0 {
		maxTokens = DefaultDecisionMaxTokensPerRun
		if v := strings.TrimSpace(os.Getenv("AEGIS_DECISION_MAX_TOKENS_PER_RUN")); v != "" {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 && n <= 5_000_000 {
				maxTokens = n
			}
		}
	}
	isSov := cfg.IsSovereign
	if isSov == nil {
		defaultSov := strings.EqualFold(strings.TrimSpace(os.Getenv("AEGIS_WORKSPACE_MODE")), "sovereign")
		isSov = func(string) bool { return defaultSov }
	}
	return &DecisionProxy{
		client:          cfg.Client,
		runs:            cfg.Runs,
		isSovereign:     isSov,
		maxCallsPerRun:  maxCalls,
		maxTokensPerRun: maxTokens,
		usageByRun:      make(map[string]*runDecisionUsage),
	}
}

func (p *DecisionProxy) usageFor(runID string) *runDecisionUsage {
	key := strings.TrimSpace(runID)
	if key == "" {
		key = "_unscoped_"
	}
	p.usageMu.Lock()
	defer p.usageMu.Unlock()
	if u, ok := p.usageByRun[key]; ok {
		return u
	}
	if len(p.usageByRun) >= maxTrackedRuns {
		// Evict map cleanly to bound memory under long-running gateway uptime.
		p.usageByRun = make(map[string]*runDecisionUsage)
	}
	u := &runDecisionUsage{}
	p.usageByRun[key] = u
	return u
}

// DecisionProxyResponse is the wire envelope returned over NATS RPC.
type DecisionProxyResponse struct {
	OK       bool   `json:"ok"`
	Op       string `json:"op,omitempty"`
	Fallback bool   `json:"fallback,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Result   any    `json:"result,omitempty"`
}

// HandleOp executes one allowlisted typed Decision 2 operation on behalf of a
// node/agent run, enforcing authoritative sovereign mode and per-run caps.
func (p *DecisionProxy) HandleOp(ctx context.Context, workspaceID, runID, op string, rawPayload json.RawMessage) (DecisionProxyResponse, error) {
	op = strings.TrimSpace(strings.ToLower(op))
	if p == nil || p.client == nil || !p.client.Enabled() {
		return DecisionProxyResponse{OK: false, Op: op, Fallback: true, Reason: "disabled"}, nil
	}
	// Authoritative run/workspace verification when RunStore is wired and runID is provided.
	if p.runs != nil && runID != "" {
		rec, ok := p.runs.Record(runID)
		if !ok || (workspaceID != "" && rec.WorkspaceID != "" && rec.WorkspaceID != workspaceID) {
			return DecisionProxyResponse{OK: false, Op: op, Fallback: true, Reason: "run_invalid"}, ErrDecisionRunInvalid
		}
		if workspaceID == "" {
			workspaceID = rec.WorkspaceID
		}
	}
	// Authoritative sovereign workspace isolation (never trusts client flags).
	if p.isSovereign(workspaceID) {
		return DecisionProxyResponse{OK: false, Op: op, Fallback: true, Reason: "sovereign"}, nil
	}

	// Enforce per-run call and token quotas before dispatching outbound HTTP.
	u := p.usageFor(runID)
	if u.tokens.Load() >= p.maxTokensPerRun {
		return DecisionProxyResponse{OK: false, Op: op, Fallback: true, Reason: "token_quota_exceeded"}, ErrDecisionQuotaExceeded
	}
	nextCall := u.calls.Add(1)
	if nextCall > int64(p.maxCallsPerRun) {
		return DecisionProxyResponse{OK: false, Op: op, Fallback: true, Reason: "call_quota_exceeded"}, ErrDecisionQuotaExceeded
	}

	switch op {
	case "rank_candidates":
		var in struct {
			Query      string                      `json:"query"`
			Candidates []decision.RerankCandidate `json:"candidates"`
			TopK       int                         `json:"top_k"`
		}
		if err := json.Unmarshal(rawPayload, &in); err != nil {
			return DecisionProxyResponse{OK: false, Op: op, Fallback: true, Reason: "bad_payload"}, err
		}
		res := p.client.RankNodeCandidates(ctx, false, in.Query, in.Candidates, in.TopK)
		u.tokens.Add(int64(res.InputTokens))
		return DecisionProxyResponse{OK: res.Source != "fallback", Op: op, Fallback: res.Source == "fallback", Result: res}, nil

	case "triage_failure":
		var in struct {
			Command   string `json:"command"`
			ExitCode  int    `json:"exit_code"`
			ErrorTail string `json:"error_tail"`
		}
		if err := json.Unmarshal(rawPayload, &in); err != nil {
			return DecisionProxyResponse{OK: false, Op: op, Fallback: true, Reason: "bad_payload"}, err
		}
		res := p.client.TriageNodeFailure(ctx, false, in.Command, in.ExitCode, in.ErrorTail)
		u.tokens.Add(int64(res.InputTokens))
		return DecisionProxyResponse{OK: res.Source != "fallback", Op: op, Fallback: res.Source == "fallback", Result: res}, nil

	case "permission_risk":
		var in struct {
			ToolTitle string `json:"tool_title"`
			ToolKind  string `json:"tool_kind"`
			RawInput  string `json:"raw_input"`
		}
		if err := json.Unmarshal(rawPayload, &in); err != nil {
			return DecisionProxyResponse{OK: false, Op: op, Fallback: true, Reason: "bad_payload"}, err
		}
		res := p.client.TriageNodePermission(ctx, false, in.ToolTitle, in.ToolKind, in.RawInput)
		u.tokens.Add(int64(res.InputTokens))
		return DecisionProxyResponse{OK: res.Source != "fallback", Op: op, Fallback: res.Source == "fallback", Result: res}, nil

	case "verify_proof":
		var in struct {
			TaskSummary string `json:"task_summary"`
			DiffStat    string `json:"diff_stat"`
			TestSummary string `json:"test_summary"`
			AnswerTail  string `json:"answer_tail"`
		}
		if err := json.Unmarshal(rawPayload, &in); err != nil {
			return DecisionProxyResponse{OK: false, Op: op, Fallback: true, Reason: "bad_payload"}, err
		}
		res := p.client.VerifyNodeProof(ctx, false, in.TaskSummary, in.DiffStat, in.TestSummary, in.AnswerTail)
		u.tokens.Add(int64(res.InputTokens))
		return DecisionProxyResponse{OK: res.Source != "fallback", Op: op, Fallback: res.Source == "fallback", Result: res}, nil

	case "classify_tier":
		var in struct {
			Prompt string `json:"prompt"`
		}
		if err := json.Unmarshal(rawPayload, &in); err != nil {
			return DecisionProxyResponse{OK: false, Op: op, Fallback: true, Reason: "bad_payload"}, err
		}
		res := p.client.ClassifyACPTurnTier(ctx, false, in.Prompt)
		u.tokens.Add(int64(res.InputTokens))
		return DecisionProxyResponse{OK: res.Source != "fallback", Op: op, Fallback: res.Source == "fallback", Result: res}, nil

	default:
		return DecisionProxyResponse{OK: false, Op: op, Fallback: true, Reason: "unknown_op"}, fmt.Errorf("%w: %q", ErrDecisionOpUnknown, op)
	}
}

// parseDecisionProxySubject extracts (workspaceID, runID) from
// "aegis.v1.<ws>.decision.<run_id>.eval".
func parseDecisionProxySubject(subject string) (workspaceID, runID string, ok bool) {
	parts := strings.Split(subject, ".")
	if len(parts) != 6 || parts[0] != "aegis" || parts[1] != "v1" || parts[3] != "decision" || parts[5] != "eval" {
		return "", "", false
	}
	if parts[2] == "" || parts[4] == "" {
		return "", "", false
	}
	return parts[2], parts[4], true
}

// BindNATS attaches a queue-grouped NATS RPC responder on DecisionProxyNATSSubject.
func (p *DecisionProxy) BindNATS(nc *nats.Conn) (*nats.Subscription, error) {
	if p == nil || nc == nil {
		return nil, errors.New("decision_proxy: nil proxy or nats connection")
	}
	return nc.QueueSubscribe(DecisionProxyNATSSubject, DecisionProxyNATSQueue, func(msg *nats.Msg) {
		if msg == nil || msg.Reply == "" {
			return
		}
		wsID, runID, ok := parseDecisionProxySubject(msg.Subject)
		if !ok {
			b, _ := json.Marshal(DecisionProxyResponse{OK: false, Fallback: true, Reason: "invalid_subject"})
			_ = msg.Respond(b)
			return
		}
		var env struct {
			Op      string          `json:"op"`
			Payload json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal(msg.Data, &env); err != nil {
			b, _ := json.Marshal(DecisionProxyResponse{OK: false, Fallback: true, Reason: "invalid_json"})
			_ = msg.Respond(b)
			return
		}
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
			defer cancel()
			resp, _ := p.HandleOp(ctx, wsID, runID, env.Op, env.Payload)
			b, _ := json.Marshal(resp)
			_ = msg.Respond(b)
		}()
	})
}
