#!/usr/bin/env node
// scripts/spikes/acp_probe.mjs - ACP feasibility probe (F-learnings Task 11).
//
// ZERO-DEPENDENCY JSON-RPC-over-stdio driver: spawn an ACP-compatible agent,
// send initialize, capture what comes back, and report whether a wire
// strategy "acp" in the engine matrix could replace per-engine integrations.
//
// Pin discipline (learning from OpenHands: they pin agent-client-protocol
// BELOW 0.11 because 0.11 broke their SDK): this probe speaks the raw wire
// protocol on purpose, so the protocol version in use is whatever the agent
// answers with - record it in the findings, never assume a latest.
//
// Usage:
//   ACP_AGENT_CMD='claude --acp' node scripts/spikes/acp_probe.mjs
//   ACP_AGENT_CMD='codex acp' node scripts/spikes/acp_probe.mjs
// Status: READY TO RUN - the live handshake has not been executed in this
// session yet (needs one ACP agent binary); findings doc is a DRAFT until
// then. See docs/superpowers/specs/2026-09-15-aegis-acp-spike.md.

import { spawn } from 'node:child_process';

const cmd = process.env.ACP_AGENT_CMD;
if (!cmd) {
  console.error('usage: ACP_AGENT_CMD="<agent acp command>" node scripts/spikes/acp_probe.mjs');
  process.exit(2);
}

const parts = cmd.split(' ');
const bin = parts[0];
const args = parts.slice(1);

const child = spawn(bin, args, { stdio: ['pipe', 'pipe', 'pipe'] });
const seen = [];
let nextId = 1;

child.stdout.on('data', (chunk) => {
  for (const line of String(chunk).split('\n')) {
    const t = line.trim();
    if (!t) continue;
    try {
      const msg = JSON.parse(t);
      if (msg.id === 2 && msg.result && msg.result.sessionId) sessionIdRef.v = msg.result.sessionId;
      seen.push(msg);
    } catch {
      seen.push({ raw: t.slice(0, 200) }); // non-JSON banner lines are evidence too
    }
  }
});
child.stderr.on('data', (c) => seen.push({ stderr: String(c).slice(0, 200) }));

const sessionIdRef = { v: null };
const send = (obj) => child.stdin.write(JSON.stringify(obj) + '\n');

// LSP-style initialize handshake shape; adjust per the agent's ACP dialect.
send({ jsonrpc: '2.0', id: nextId++, method: 'initialize', params: { protocolVersion: 1, clientInfo: { name: 'aegis-spike', version: '0.0.1' } } });

setTimeout(() => send({ jsonrpc: '2.0', id: nextId++, method: 'session/new', params: { cwd: process.cwd(), mcpServers: [] } }), Number(process.env.ACP_SESSION_DELAY_MS ?? 2000));
setTimeout(() => { if (sessionIdRef.v) { send({ jsonrpc: '2.0', id: nextId++, method: 'session/prompt', params: { sessionId: sessionIdRef.v, prompt: [{ type: 'text', text: 'Tra loi ngan: 1+1=?' }] } }); } }, Number(process.env.ACP_PROMPT_DELAY_MS ?? 6000));
setTimeout(() => {
  child.kill('SIGTERM');
  console.log(JSON.stringify({ agent: cmd, responses: seen }, null, 2));
  process.exit(0);
}, Number(process.env.ACP_PROBE_WINDOW_MS ?? 10000));
