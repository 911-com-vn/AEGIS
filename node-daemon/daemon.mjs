#!/usr/bin/env node
// node-daemon/daemon.mjs — AEGIS Node Daemon entrypoint (arch §11.1)
//
// Responsibilities (per arch §11.1):
// 1. Hold outbound WSS tunnel to Gateway (Task 3)
// 2. Pull work when active=true (Task 9 standby)
// 3. Container lifecycle: create, attach volume, cgroups limit, cleanup (Task 5)
// 4. Process lifecycle: spawn, stream, interrupt, reap
// 5. Normalize engine output -> Envelope events (Task 2 + 6)
// 6. Manage worktree + lease (Task F8 — deferred)
// 7. Buffer events to disk when Gateway down (Task 4)
//
// This stub starts the daemon with CLI args parsed but no business logic
// yet. Each task in this plan replaces a stub with the real implementation.

import minimist from 'minimist';

const argv = minimist(process.argv.slice(2), {
  string: ['gateway-url', 'node-id', 'workspace-mount'],
  boolean: ['help'],
  alias: { h: 'help', u: 'gateway-url', n: 'node-id' },
  default: {
    'node-id': 'node_local_01',
    'gateway-url': 'ws://localhost:8443/aegis/v1/tunnel',
    'workspace-mount': '/var/data/workspaces:/app/workspaces:rw',
  },
});

if (argv.help) {
  console.log(`aegis-node --node-id=<id> --gateway-url=<wss://...> [--workspace-mount=<src:dst:mode>]

AEGIS Node Daemon — runs Coding Agents in hardened Docker containers.

Options:
  --node-id           Node identifier (default: node_local_01)
  --gateway-url       WebSocket endpoint (default: ws://localhost:8443/...)
  --workspace-mount   Bind mount src:dst:mode (default: /var/data/workspaces:...)
  -h, --help          Show this help`);
  process.exit(0);
}

console.log(`aegis-node starting
  node-id:        ${argv['node-id']}
  gateway-url:    ${argv['gateway-url']}
  workspace-mount: ${argv['workspace-mount']}`);

// Modules wired in subsequent tasks:
//   - tunnel (Task 3):     outbound WSS connection to Gateway
//   - nats_client (Task 2): publish Envelope events to JetStream
//   - event_buffer (Task 4): 200MB ring buffer for offline survival
//   - container (Task 5):  spawn agent in Docker with isolation flags
//   - wrapper (Task 6):    parse agent JSONL stdout into Envelopes

process.on('SIGINT', () => {
  console.log('aegis-node: received SIGINT, shutting down');
  process.exit(0);
});

process.on('SIGTERM', () => {
  console.log('aegis-node: received SIGTERM, shutting down');
  process.exit(0);
});

// Stub: keep process alive until interrupted.
// Real loop will subscribe to NATS for inbound dispatch + tunnel heartbeats.
setInterval(() => {}, 1 << 30);