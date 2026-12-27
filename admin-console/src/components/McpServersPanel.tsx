import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  deleteMCPServer,
  listMCPAgentGrants,
  listMCPServers,
  setMCPAgentGrant,
  upsertMCPServer,
  type MCPServerSpec,
} from '~/api/mcp';
import {
  listMCPToolPolicies,
  listMCPTrustRules,
  revokeMCPTrustRule,
  runMCPSmokeCheck,
  upsertMCPToolPolicy,
  type MCPSmokeCheck,
} from '~/api/collab';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '~/components/ui/card';
import { emitToast } from '~/components/ToastHost';

function hasToolRestriction(s: MCPServerSpec): boolean {
  return Boolean((s.tool_allowlist && s.tool_allowlist.length > 0) || (s.tool_denylist && s.tool_denylist.length > 0));
}

export function McpServersPanel() {
  const qc = useQueryClient();
  const [name, setName] = useState('');
  const [transport, setTransport] = useState<'stdio' | 'http' | 'sse'>('http');
  const [endpoint, setEndpoint] = useState('');
  const [argsRaw, setArgsRaw] = useState('');
  const [grantAgent, setGrantAgent] = useState('');
  const [grantServer, setGrantServer] = useState('');
  const [polWorkspace, setPolWorkspace] = useState('ws_default');
  const [polServer, setPolServer] = useState('');
  const [polTool, setPolTool] = useState('*');
  const [polRisk, setPolRisk] = useState<'read' | 'write' | 'destructive'>('read');
  const [polAction, setPolAction] = useState<'allow' | 'require_approval' | 'block'>('allow');
  const [smokeResult, setSmokeResult] = useState<{ ok: boolean; checks: MCPSmokeCheck[] } | null>(null);

  const policiesQ = useQuery({
    queryKey: ['mcp', 'policies'],
    queryFn: () => listMCPToolPolicies(),
    staleTime: 15_000,
  });

  const trustRulesQ = useQuery({
    queryKey: ['mcp', 'trust-rules'],
    queryFn: () => listMCPTrustRules(),
    staleTime: 15_000,
  });

  const savePolicy = useMutation({
    mutationFn: () =>
      upsertMCPToolPolicy({
        workspace_id: polWorkspace.trim() || 'ws_default',
        server_name: polServer.trim(),
        tool_name: polTool.trim() || '*',
        risk_level: polRisk,
        policy_action: polAction,
        status: 'active',
      }),
    onSuccess: () => {
      setPolServer('');
      setPolTool('*');
      void qc.invalidateQueries({ queryKey: ['mcp', 'policies'] });
      emitToast('Đã lưu MCP Tool Policy.', 'default');
    },
    onError: (err: Error) => emitToast(`Lỗi lưu MCP Policy: ${err.message}`, 'error'),
  });

  const revokeTrust = useMutation({
    mutationFn: (id: string) => revokeMCPTrustRule(id),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['mcp', 'trust-rules'] });
      emitToast('Đã thu hồi MCP Trust Rule.', 'default');
    },
    onError: (err: Error) => emitToast(err.message, 'error'),
  });

  const smokeMut = useMutation({
    mutationFn: () => runMCPSmokeCheck(polWorkspace.trim() || 'ws_default'),
    onSuccess: (res) => {
      setSmokeResult(res);
      emitToast(res.ok ? 'MCP Smoke Check: 3/3 PASS.' : 'MCP Smoke Check có hạng mục lỗi.', res.ok ? 'default' : 'error');
    },
    onError: (err: Error) => emitToast(`Smoke check lỗi: ${err.message}`, 'error'),
  });

  const serversQ = useQuery({
    queryKey: ['mcp', 'servers'],
    queryFn: listMCPServers,
    staleTime: 15_000,
  });

  const grantsQ = useQuery({
    queryKey: ['mcp', 'access'],
    queryFn: listMCPAgentGrants,
    staleTime: 15_000,
  });

  const saveServer = useMutation({
    mutationFn: async () => {
      const cleanName = name.trim();
      if (!cleanName) throw new Error('Tên MCP server là bắt buộc');
      if (transport === 'stdio') {
        const args = argsRaw
          .split(/\s+/)
          .map((x) => x.trim())
          .filter(Boolean);
        return upsertMCPServer(cleanName, {
          transport,
          command: endpoint.trim(),
          args,
          enabled: true,
        });
      }
      return upsertMCPServer(cleanName, {
        transport,
        url: endpoint.trim(),
        enabled: true,
      });
    },
    onSuccess: () => {
      setName('');
      setEndpoint('');
      setArgsRaw('');
      void qc.invalidateQueries({ queryKey: ['mcp', 'servers'] });
      emitToast('Đã lưu cấu hình MCP server.', 'default');
    },
    onError: (err: Error) => {
      emitToast(`Không thể lưu MCP server: ${err.message}`, 'error');
    },
  });

  const toggleServer = useMutation({
    mutationFn: (s: MCPServerSpec) =>
      upsertMCPServer(s.name, {
        transport: s.transport,
        command: s.command,
        args: s.args,
        url: s.url,
        tool_allowlist: s.tool_allowlist,
        tool_denylist: s.tool_denylist,
        enabled: !s.enabled,
      }),
    onSuccess: () => void qc.invalidateQueries({ queryKey: ['mcp', 'servers'] }),
    onError: (err: Error) => emitToast(err.message, 'error'),
  });

  const removeServer = useMutation({
    mutationFn: (serverName: string) => deleteMCPServer(serverName),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['mcp', 'servers'] });
      void qc.invalidateQueries({ queryKey: ['mcp', 'access'] });
      emitToast('Đã xoá MCP server.', 'default');
    },
    onError: (err: Error) => emitToast(err.message, 'error'),
  });

  const saveGrant = useMutation({
    mutationFn: ({ agentId, serverName, allowed }: { agentId: string; serverName: string; allowed: boolean }) =>
      setMCPAgentGrant(agentId.trim(), serverName.trim(), allowed),
    onSuccess: () => {
      setGrantAgent('');
      setGrantServer('');
      void qc.invalidateQueries({ queryKey: ['mcp', 'access'] });
      emitToast('Đã cập nhật quyền MCP theo agent.', 'default');
    },
    onError: (err: Error) => emitToast(err.message, 'error'),
  });

  const servers = serversQ.data?.servers ?? [];
  const grants = grantsQ.data?.items ?? [];

  return (
    <Card className="max-w-[720px]">
      <CardHeader className="pb-3">
        <CardTitle className="text-base">MCP Servers &amp; Agent Access (SSOT)</CardTitle>
        <CardDescription>
          Danh mục MCP dùng chung cho Claude, Codex (<code>config.toml</code>), và ACP (<code>agy</code>,{' '}
          <code>opencode</code>). Server có <code>tool_allowlist/denylist</code> tự động bị chặn forward (Orca #41).
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-4">
        <div className="rounded-lg border border-border overflow-x-auto">
          <table className="w-full text-xs">
            <thead className="bg-muted/50 text-left">
              <tr>
                <th className="px-3 py-2">Server</th>
                <th className="px-3 py-2">Transport</th>
                <th className="px-3 py-2">Command / URL</th>
                <th className="px-3 py-2">Trạng thái</th>
                <th className="px-3 py-2 text-right">Thao tác</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-border">
              {servers.length === 0 ? (
                <tr>
                  <td colSpan={5} className="px-3 py-3 text-muted-foreground">
                    Chưa có MCP server nào trong Postgres <code>mcp_servers</code>.
                  </td>
                </tr>
              ) : (
                servers.map((s) => (
                  <tr key={s.name}>
                    <td className="px-3 py-2 font-mono font-medium">{s.name}</td>
                    <td className="px-3 py-2">
                      <Badge variant="outline">{s.transport}</Badge>
                    </td>
                    <td className="px-3 py-2 font-mono truncate max-w-[200px]">
                      {s.transport === 'stdio'
                        ? [s.command, ...(s.args ?? [])].filter(Boolean).join(' ')
                        : s.url || '—'}
                    </td>
                    <td className="px-3 py-2 space-x-1">
                      <Badge variant={s.enabled ? 'success' : 'secondary'}>
                        {s.enabled ? 'enabled' : 'disabled'}
                      </Badge>
                      {hasToolRestriction(s) ? (
                        <Badge variant="warning">restricted (blocked)</Badge>
                      ) : null}
                    </td>
                    <td className="px-3 py-2 text-right space-x-1 whitespace-nowrap">
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        onClick={() => toggleServer.mutate(s)}
                      >
                        {s.enabled ? 'Tắt' : 'Bật'}
                      </Button>
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        onClick={() => removeServer.mutate(s.name)}
                      >
                        Xoá
                      </Button>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>

        <form
          className="grid grid-cols-1 md:grid-cols-4 gap-2 items-end"
          onSubmit={(e) => {
            e.preventDefault();
            saveServer.mutate();
          }}
        >
          <Input
            placeholder="Tên server (vd: docs)"
            value={name}
            onChange={(e) => setName(e.target.value)}
            aria-label="MCP server name"
          />
          <select
            className="h-9 rounded-md border border-input bg-background px-2 text-xs"
            value={transport}
            onChange={(e) => setTransport(e.target.value as 'stdio' | 'http' | 'sse')}
            aria-label="MCP transport"
          >
            <option value="http">http</option>
            <option value="sse">sse</option>
            <option value="stdio">stdio</option>
          </select>
          <Input
            placeholder={transport === 'stdio' ? 'command (vd: gitnexus)' : 'https://...'}
            value={endpoint}
            onChange={(e) => setEndpoint(e.target.value)}
            aria-label="MCP endpoint"
          />
          <Button type="submit" size="sm" disabled={saveServer.isPending || !name.trim() || !endpoint.trim()}>
            Thêm / Cập nhật
          </Button>
          {transport === 'stdio' ? (
            <Input
              className="md:col-span-4"
              placeholder="Args (cách nhau bằng khoảng trắng, vd: mcp --ro)"
              value={argsRaw}
              onChange={(e) => setArgsRaw(e.target.value)}
              aria-label="MCP args"
            />
          ) : null}
        </form>

        <div className="pt-2 border-t border-border space-y-2">
          <div className="flex items-center justify-between">
            <h4 className="text-xs font-semibold">Per-agent MCP Access Grants</h4>
            {grantsQ.data?.storage ? (
              <Badge variant="outline">{grantsQ.data.storage}</Badge>
            ) : null}
          </div>
          {grants.length > 0 ? (
            <div className="flex flex-wrap gap-1.5">
              {grants.map((g) => (
                <button
                  key={`${g.agent_id}:${g.server_name}`}
                  type="button"
                  onClick={() =>
                    saveGrant.mutate({ agentId: g.agent_id, serverName: g.server_name, allowed: !g.allowed })
                  }
                  className="text-[11px] px-2 py-1 rounded border border-border hover:bg-muted/50 font-mono"
                  title="Bấm để đảo trạng thái cho phép/chặn"
                >
                  {g.agent_id} → {g.server_name}:{' '}
                  <strong className={g.allowed ? 'text-emerald-600' : 'text-red-600'}>
                    {g.allowed ? 'allow' : 'deny'}
                  </strong>
                </button>
              ))}
            </div>
          ) : (
            <p className="text-xs text-muted-foreground">
              Chưa có rule riêng — mặc định cho phép trừ khi đặt <code>deny</code> cho agent/worker cụ thể.
            </p>
          )}
          <div className="flex flex-wrap gap-2 items-center">
            <Input
              className="max-w-[180px]"
              placeholder="agent / worker id"
              value={grantAgent}
              onChange={(e) => setGrantAgent(e.target.value)}
            />
            <Input
              className="max-w-[180px]"
              placeholder="server name"
              value={grantServer}
              onChange={(e) => setGrantServer(e.target.value)}
            />
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={!grantAgent.trim() || !grantServer.trim()}
              onClick={() =>
                saveGrant.mutate({ agentId: grantAgent, serverName: grantServer, allowed: true })
              }
            >
              Allow
            </Button>
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={!grantAgent.trim() || !grantServer.trim()}
              onClick={() =>
                saveGrant.mutate({ agentId: grantAgent, serverName: grantServer, allowed: false })
              }
            >
              Deny
            </Button>
          </div>
        </div>

        <div className="pt-3 border-t border-border space-y-2.5" data-testid="mcp-governance-section">
          <div className="flex items-center justify-between gap-2 flex-wrap">
            <h4 className="text-xs font-semibold">MCP Governance Policies &amp; Smoke Check</h4>
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={smokeMut.isPending}
              onClick={() => smokeMut.mutate()}
            >
              {smokeMut.isPending ? 'Đang chạy Smoke…' : 'Run MCP Smoke Check'}
            </Button>
          </div>

          {smokeResult ? (
            <div className="flex flex-wrap gap-1.5 text-xs">
              {smokeResult.checks.map((ck) => (
                <Badge key={ck.name} variant={ck.ok ? 'default' : 'destructive'}>
                  {ck.ok ? '✓' : '✗'} {ck.name} ({ck.decision})
                </Badge>
              ))}
            </div>
          ) : null}

          <div className="flex flex-wrap gap-2 items-center">
            <Input
              className="max-w-[120px] h-8 text-xs"
              placeholder="workspace"
              value={polWorkspace}
              onChange={(e) => setPolWorkspace(e.target.value)}
            />
            <Input
              className="max-w-[130px] h-8 text-xs"
              placeholder="server name"
              value={polServer}
              onChange={(e) => setPolServer(e.target.value)}
            />
            <Input
              className="max-w-[120px] h-8 text-xs"
              placeholder="tool (*)"
              value={polTool}
              onChange={(e) => setPolTool(e.target.value)}
            />
            <select
              aria-label="MCP policy risk"
              className="h-8 rounded-md border border-input bg-background px-2 text-xs"
              value={polRisk}
              onChange={(e) => setPolRisk(e.target.value as 'read' | 'write' | 'destructive')}
            >
              <option value="read">read</option>
              <option value="write">write</option>
              <option value="destructive">destructive</option>
            </select>
            <select
              aria-label="MCP policy action"
              className="h-8 rounded-md border border-input bg-background px-2 text-xs"
              value={polAction}
              onChange={(e) => setPolAction(e.target.value as 'allow' | 'require_approval' | 'block')}
            >
              <option value="allow">allow</option>
              <option value="require_approval">require_approval</option>
              <option value="block">block</option>
            </select>
            <Button
              type="button"
              size="sm"
              disabled={!polServer.trim() || savePolicy.isPending}
              onClick={() => savePolicy.mutate()}
            >
              Lưu Policy
            </Button>
          </div>

          {(policiesQ.data?.policies ?? []).length > 0 ? (
            <div className="space-y-1">
              {(policiesQ.data?.policies ?? []).map((p) => (
                <div
                  key={p.id}
                  className="text-[11px] font-mono flex items-center justify-between gap-2 px-2 py-1 rounded border border-border"
                >
                  <span>
                    {p.workspace_id} • {p.server_name}/{p.tool_name}
                  </span>
                  <div className="flex items-center gap-1.5">
                    <Badge variant="outline">{p.risk_level}</Badge>
                    <Badge variant={p.policy_action === 'block' ? 'destructive' : 'secondary'}>
                      {p.policy_action}
                    </Badge>
                  </div>
                </div>
              ))}
            </div>
          ) : (
            <p className="text-xs text-muted-foreground">Chưa có MCP tool policy riêng.</p>
          )}

          {(trustRulesQ.data?.trust_rules ?? []).length > 0 ? (
            <div className="space-y-1 pt-1">
              <div className="text-[11px] font-semibold text-muted-foreground">Revocable Trust Rules</div>
              {(trustRulesQ.data?.trust_rules ?? []).map((tr) => (
                <div
                  key={tr.id}
                  className="text-[11px] font-mono flex items-center justify-between gap-2 px-2 py-1 rounded border border-border"
                >
                  <span>
                    {tr.principal_id} → {tr.server_name}/{tr.tool_name}
                  </span>
                  {tr.revoked_at ? (
                    <Badge variant="outline">revoked</Badge>
                  ) : (
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      className="h-6 text-[11px]"
                      onClick={() => revokeTrust.mutate(tr.id)}
                    >
                      Revoke
                    </Button>
                  )}
                </div>
              ))}
            </div>
          ) : null}
        </div>
      </CardContent>
    </Card>
  );
}
