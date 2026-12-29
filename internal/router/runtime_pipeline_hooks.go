package router

import (
	"context"

	"github.com/aegis/aegis/internal/capability"
)

// TunnelLifecycleHooks receives tunnel identity/heartbeat events so gatewayd
// can persist relay_fences (0025) and node_machine_metrics (0025) without
// changing RegisterTunnelRoute's signature.
type TunnelLifecycleHooks struct {
	OnIdentity func(ctx context.Context, nodeID string)
	OnMetrics  func(ctx context.Context, rec NodeMetricRecord)
}

var (
	// ApprovalAutoPolicyHook evaluates whether a low-risk approval for
	// principalID is eligible for auto-approval per approval_automation_policies.
	ApprovalAutoPolicyHook func(ctx context.Context, principalID string, risk capability.RiskClass) bool

	// MCPAccessCheckHook verifies whether principalID is permitted to invoke
	// toolName according to mcp_agent_grants.
	MCPAccessCheckHook func(ctx context.Context, principalID, toolName string) bool

	// DispatchMemoryHook returns what a person's run may know: the approved notes
	// of the workspace, and that person's own. userID is "" for other callers.
	DispatchMemoryHook func(ctx context.Context, workspaceID, userID string) string

	// DispatchMCPServersHook returns enabled, unrestricted MCP servers from the
	// SSOT registry formatted for the target engine on POST /api/v1/runs.
	DispatchMCPServersHook func(engine string) map[string]MCPServerSpec

	// DispatchMCPServersForAgentHook returns enabled, unrestricted MCP servers
	// filtered by per-agent mcp_agent_grants for engine and agentID.
	DispatchMCPServersForAgentHook func(engine, agentID string) map[string]MCPServerSpec

	// FollowupSteerHook attempts immediate mid-turn steering when a follow-up
	// is posted with busy_mode="steer" against a live run.
	FollowupSteerHook func(ctx context.Context, runID, text, principalID string) (bool, error)

	// RunCancelledHook notifies F16 work items when a run is cancelled via HTTP
	// so stage_runs/work_items transition even if a node dropped the dispatch
	// before emitting run.cancelled on NATS.
	RunCancelledHook func(ctx context.Context, runID, cancelledBy string)

	// TunnelOpsHooks wires tunnel registration fences and node machine metrics.
	TunnelOpsHooks *TunnelLifecycleHooks
)
