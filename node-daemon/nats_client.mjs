// node-daemon/nats_client.mjs — NATS JetStream client (arch §5.3)
//
// Subject schema (locked in F1 design supplement D1):
//   aegis.v1.<workspace_id>.<domain>.<node_id>.<run_id>.<type>
// where domain is one of: run, approval, node, delegation, lease.
//
// Streams (per arch §5.3):
//   AEGIS_RUNS    retention 7d / 20GB — created on first publish (idempotent)
//   AEGIS_CONTROL retention 90d       — created in F5
//   AEGIS_AUDIT   no expiry          — created in F3
//
// API note (v3.4.0): @nats-io/nats-core does NOT export `connect` or
// `StringCodec` — `connect` lives in the runtime-specific transport module
// (@nats-io/transport-node for Node), and StringCodec was removed in v3.
// We use TextEncoder (Node built-in) for payload encoding, matching the v3
// pattern. `js.publish` accepts `Uint8Array | string` (the Payload type) so
// passing the encoded bytes is equivalent to passing the string directly.

import { connect } from '@nats-io/transport-node';
import { natsConnectOptions } from './nats_url.mjs';
import { CANCEL_SUBJECT, catchUpOnReconnect, createCancelCatchup } from './cancel_catchup.mjs';
import { AckPolicy, DeliverPolicy, jetstreamManager, jetstream } from '@nats-io/jetstream';

const textEncoder = new TextEncoder();

const STREAM_NAME = 'AEGIS_RUNS';
const STREAM_SUBJECTS = ['aegis.v1.*.run.>'];

/**
 * Construct canonical NATS subject for an event.
 * @param {{workspaceId: string, domain: string, nodeId: string, runId: string, type: string}} parts
 * @returns {string}
 */
export function subjectFor({ workspaceId, domain, nodeId, runId, type }) {
  return `aegis.v1.${workspaceId}.${domain}.${nodeId}.${runId}.${type}`;
}

/**
 * NATS hands out a Uint8Array, whose toString() is a comma-separated byte list,
 * not the text. Over TLS that is what arrives, so give handlers a Buffer.
 */
export function asBuffer(data) {
  return Buffer.from(data.buffer, data.byteOffset, data.byteLength);
}

async function ensureRunStream(nc) {
  const jsm = await jetstreamManager(nc);
  // Idempotent stream lookup: reuse AEGIS_RUNS or any existing stream that
  // already covers aegis.v1.*.run.> (such as gatewayd's AEGIS_RUN_EVENTS).
  const hasCoveringStream = async () => {
    try {
      await jsm.streams.info(STREAM_NAME);
      return true;
    } catch { /* check subject owner below */ }
    try {
      const existing = await jsm.streams.find(STREAM_SUBJECTS[0]);
      if (existing) return true;
    } catch { /* fall through to stream creation */ }
    return false;
  };
  if (!(await hasCoveringStream())) {
    try {
      await jsm.streams.add({
        name: STREAM_NAME,
        subjects: STREAM_SUBJECTS,
        retention: 'limits',
        max_age: 7 * 24 * 60 * 60 * 1_000_000_000, // 7 days in ns
        max_bytes: 20 * 1024 * 1024 * 1024,        // 20 GB
        storage: 'file',
      });
    } catch (err) {
      if (!/overlap/i.test(err?.message ?? '') || !(await hasCoveringStream())) {
        throw err;
      }
    }
  }
}

/**
 * Connect to NATS, ensure AEGIS_RUNS stream exists, return a client.
 * @param {{url?: string, name?: string}} opts
 * @returns {Promise<{ nc: object, js: object, publish: Function, close: Function }>}
 */
export async function createNatsClient(opts = {}) {
  const url = opts.url ?? process.env.AEGIS_NATS_URL ?? 'nats://localhost:4222';
  const nc = await connect({
    ...natsConnectOptions(url),
    name: opts.name ?? 'aegis-node',
    // The library gives up for good after 10 attempts, about 20 seconds. The node
    // would then look online through its tunnel, but receive nothing.
    maxReconnectAttempts: -1,
    // Notice a dead connection in about a minute instead of six.
    pingInterval: 20_000,
  });

  try {
    await ensureRunStream(nc);
  } catch (err) {
    // An open connection keeps the process alive and nothing else will close it.
    await nc.close().catch(() => {});
    throw err;
  }

  const js = jetstream(nc);
  let connected = true;
  void (async () => {
    for await (const s of nc.status()) {
      if (s.type === 'disconnect') connected = false;
      if (s.type === 'reconnect') connected = true;
    }
  })();

  // Subscribe to inbound dispatch subjects scoped to THIS node when nodeId is
  // supplied (`aegis.v1.<ws>.run.<node_id>.<run_id>.dispatch`), preventing
  // multi-node clusters from duplicating every run across all nodes.
  const onMessage = opts.onMessage;
  if (typeof onMessage === 'function') {
    const dispatchSub = opts.nodeId
      ? `aegis.v1.*.run.${opts.nodeId}.*.dispatch`
      : 'aegis.v1.*.run.*.*.dispatch';
    nc.subscribe(dispatchSub, {
      callback: (err, msg) => {
        if (err) return;
        onMessage(msg.subject, asBuffer(msg.data), { nc, reply: msg.reply }).catch((e) => {
          console.warn('aegis-node: dispatch handler error:', e?.message ?? e);
        });
      },
    });
  }
  const onSteer = opts.onSteer;
  if (typeof onSteer === 'function') {
    nc.subscribe('aegis.v1.*.run.*.steer', {
      callback: (err, msg) => {
        if (err) return;
        Promise.resolve(onSteer(msg.subject, asBuffer(msg.data))).catch((e) => {
          console.warn('aegis-node: steer handler error:', e?.message ?? e);
        });
      },
    });
  }

  // Run cancellation: aegis.v1.<ws>.run.cancel, payload = run id. The subject
  // names no node, so every node hears it and the one holding the run acts.
  const onCancel = opts.onCancel;
  if (typeof onCancel === 'function') {
    nc.subscribe(CANCEL_SUBJECT, {
      callback: (err, msg) => {
        if (err) return;
        try {
          onCancel(new TextDecoder().decode(msg.data).trim());
        } catch (e) {
          console.warn('aegis-node: cancel handler error:', e?.message ?? e);
        }
      },
    });
    try {
      const catchup = await createCancelCatchup({ jsm: await jetstreamManager(nc), js, onCancel });
      void catchUpOnReconnect({ nc, catchup });
    } catch (err) {
      console.warn('aegis-node: cancels sent while disconnected will be missed:', err?.message ?? err);
    }
  }

  // A run interrupt. Every node hears it and only the one holding the run
  // answers. The reply address is in the payload: JetStream records this
  // subject, and would itself answer a message that has a reply subject.
  const onInterrupt = opts.onInterrupt;
  if (typeof onInterrupt === 'function') {
    nc.subscribe('aegis.v1.*.run.interrupt', {
      callback: async (err, msg) => {
        if (err) return;
        try {
          const { interrupt, reply_to: replyTo } = msg.json();
          const outcome = await onInterrupt(interrupt);
          if (outcome !== 'unknown' && /^_INBOX\./.test(replyTo)) nc.publish(replyTo, outcome);
        } catch (e) {
          console.warn('aegis-node: interrupt handler error:', e?.message ?? e);
        }
      },
    });
  }

  return {
    nc,
    js,
    /**
     * Publish a serialized event to a subject.
     * @param {string} subject
     * @param {string} payload  — already-serialized JSON string
     * @param {{msgID?: string}} [pubOpts] the stream keeps one message per msgID
     */
    async publish(subject, payload, { msgID } = {}) {
      await js.publish(subject, textEncoder.encode(payload), msgID ? { msgID } : {});
    },
    connected: () => connected && !nc.isClosed(),
    maxPayload: () => nc.info?.max_payload ?? 1024 * 1024,
    async close() {
      await nc.drain();
    },
  };
}

/**
 * Connect like createNatsClient, but keep trying: NATS may start after the node,
 * and may have no room for the node's stream until the gateway has made its own.
 * @param {object} opts passed to createNatsClient
 * @param {{retryMs?: number, maxRetryMs?: number, log?: (m: string) => void, create?: Function}} [retry]
 */
export async function connectNatsWithRetry(opts, { retryMs = 1_000, maxRetryMs = 15_000, log = console.warn, create = createNatsClient } = {}) {
  for (let wait = retryMs; ; wait = Math.min(wait * 2, maxRetryMs)) {
    try {
      return await create(opts);
    } catch (err) {
      log(`aegis-node: cannot use NATS yet, next try in ${wait / 1000}s: ${err?.message ?? err}`);
      await new Promise((resolve) => { setTimeout(resolve, wait); });
    }
  }
}
