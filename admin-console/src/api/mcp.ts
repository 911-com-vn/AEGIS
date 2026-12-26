import { api, apiFetch } from './client';

export interface MCPServerSpec {
  name: string;
  transport: 'stdio' | 'http' | 'sse';
  command?: string;
  args?: string[];
  url?: string;
  env?: Record<string, string>;
  headers?: Record<string, string>;
  tool_allowlist?: string[];
  tool_denylist?: string[];
  enabled: boolean;
}

export interface MCPAgentGrant {
  agent_id: string;
  server_name: string;
  allowed: boolean;
}

export const listMCPServers = () =>
  apiFetch<{ servers: MCPServerSpec[] }>(api('/mcp/servers'));

export const upsertMCPServer = (name: string, spec: Omit<MCPServerSpec, 'name'> & { name?: string }) =>
  apiFetch<{ server: MCPServerSpec }>(api(`/mcp/servers/${encodeURIComponent(name)}`), {
    method: 'PUT',
    body: JSON.stringify({ ...spec, name }),
  });

export const deleteMCPServer = (name: string) =>
  apiFetch<{ deleted: boolean }>(api(`/mcp/servers/${encodeURIComponent(name)}`), {
    method: 'DELETE',
  });

export const listMCPAgentGrants = () =>
  apiFetch<{ items: MCPAgentGrant[]; storage: string }>(api('/mcp/access'));

export const setMCPAgentGrant = (agentId: string, serverName: string, allowed: boolean) =>
  apiFetch<{ allowed: boolean; storage: string }>(
    api(`/mcp/access/${encodeURIComponent(agentId)}/${encodeURIComponent(serverName)}`),
    {
      method: 'PUT',
      body: JSON.stringify({ allowed }),
    },
  );
