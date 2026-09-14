// node-daemon/executors/acp.mjs - ACP wire engine (F-learnings Task 11
// production step; shapes measured LIVE 2026-09-14 against claude-code-acp,
// see docs/superpowers/specs/2026-09-15-aegis-acp-spike.md).
//
// One integration replaces per-engine CLI parsing: initialize (protocolVersion
// must be a NUMBER), session/new (params {cwd, mcpServers: ARRAY}), then
// session/prompt. The agent streams session/update notifications:
//   params.update.sessionUpdate === 'agent_message_chunk' + content{type,text}
// maps 1:1 onto run.output.delta; the request response carries stopReason
// (end_turn) - the terminal event. Errors also stream as chunks.
// Pin discipline: claude-code-acp depends on @zed-industries/
// agent-client-protocol@0.1.2 which is RENAMED to @agentclientprotocol/sdk -
// production installs pin the new name; never pull latest.

import { spawn } from 'node:child_process';

const ACP_PROTOCOL_VERSION = 1;

// Translate one session/update notification into the daemon's onAgentEvent
// contract. Pure - the unit test drives it with shapes captured live.
export function mapACPUpdate(update) {
  if (!update) return [];
  const kind = update.sessionUpdate;
  if (kind === 'agent_message_chunk') {
    const c = update.content ?? {};
    if (c.type === 'text') {
      return [{ kind: 'stdout', event: { type: 'run.output.delta', text: String(c.text ?? '') } }];
    }
    return [{ kind: 'stdout', event: { type: 'run.output.chunk', content: c } }];
  }
  if (kind === 'tool_call') {
    return [{ kind: 'stdout', event: { type: 'run.tool.invoked', tool_name: update.title ?? update.kind ?? 'tool', args_digest: 'acp' } }];
  }
  return []; // plan/user chunks are not run events (yet)
}

// Drive one ACP prompt turn end-to-end. opts.spawn injects the child for
// tests; production spawns the adapter binary (worker image installs it).
export function runACPAgent(prompt, onAgentEvent, opts = {}) {
  const cmd = opts.command ?? 'claude-code-acp';
  const cwd = opts.cwd ?? process.cwd();
  const child = spawn(cmd, [], { stdio: ['pipe', 'pipe', 'pipe'] });
  let nextId = 1;
  const sessionIdRef = { v: null };
  let stopSeen = false;
  child.stdout.on('data', (chunk) => {
    for (const line of String(chunk).split('\n')) {
      const t = line.trim();
      if (!t) continue;
      let msg;
      try { msg = JSON.parse(t); } catch { continue; }
      if (msg.id === 2 && msg.result && msg.result.sessionId) {
        sessionIdRef.v = msg.result.sessionId;
        const text = opts.promptText ?? String(prompt ?? '');
        send(child, { jsonrpc: '2.0', id: nextId++, method: 'session/prompt', params: { sessionId: sessionIdRef.v, prompt: [{ type: 'text', text }] } });
        continue;
      }
      if (msg.method === 'session/update') {
        for (const ev of mapACPUpdate(msg.params?.update)) onAgentEvent(ev);
        continue;
      }
      if (msg.id === 3 && (msg.result?.stopReason || msg.error)) {
        stopSeen = true;
        if (msg.error) {
          onAgentEvent({ kind: 'failed', error: 'acp: ' + (msg.error.message ?? 'unknown') });
        } else {
          onAgentEvent({ kind: 'eof', code: msg.result.stopReason === 'end_turn' ? 0 : 1 });
        }
      }
    }
  });
  child.stderr.on('data', () => { /* banner lines are not events */ });
  send(child, { jsonrpc: '2.0', id: nextId++, method: 'initialize', params: { protocolVersion: ACP_PROTOCOL_VERSION, clientInfo: { name: 'aegis-daemon', version: '1.0.0' } } });
  setTimeout(() => send(child, { jsonrpc: '2.0', id: nextId++, method: 'session/new', params: { cwd, mcpServers: [] } }), 500);
  child.on('exit', () => { if (!stopSeen) onAgentEvent({ kind: 'failed', error: 'acp: agent exited before stopReason' }); });
  return child;
}

function send(child, obj) {
  child.stdin.write(JSON.stringify(obj) + '\n');
}
