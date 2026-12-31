// node-daemon/decision_client.mjs — Zero-secrets NATS RPC client for the
// Gateway Decision Proxy (`aegis.v1.<ws>.run.<run_id>.decision.eval`).
//
// Always fails open (returns null) when disabled, disconnected, sovereign,
// quota-exhausted, or timed out so it NEVER blocks or breaks any agent run.
// Zero external dependencies.

const DEFAULT_TIMEOUT_MS = 2_000;
const encoder = new TextEncoder();
const decoder = new TextDecoder();

export function isNodeDecisionEnabled(env = process.env) {
  const raw = String(env?.AEGIS_NODE_DECISION_ENABLED ?? '1').trim().toLowerCase();
  return raw !== '0' && raw !== 'false' && raw !== 'off' && raw !== 'no';
}

export function buildDecisionSubject(workspaceId, runId) {
  const ws = String(workspaceId ?? '').trim();
  const rid = String(runId ?? '').trim();
  if (!ws || !rid) return '';
  return `aegis.v1.${ws}.run.${rid}.decision.eval`;
}

/**
 * Create a lightweight per-run NATS RPC client for Gateway Decision 2 ops.
 * @param {object} opts
 * @param {object} opts.nats - NATS handle exposing `.nc.request(subject, data, { timeout })`
 * @param {string} opts.workspaceId
 * @param {string} opts.runId
 * @param {number} [opts.timeoutMs]
 * @param {boolean} [opts.enabled]
 */
export function createNodeDecisionClient({
  nats,
  workspaceId,
  runId,
  timeoutMs = Number(process.env.AEGIS_NODE_DECISION_TIMEOUT_MS) || DEFAULT_TIMEOUT_MS,
  enabled = isNodeDecisionEnabled(),
} = {}) {
  const subject = buildDecisionSubject(workspaceId, runId);
  const effectiveTimeout = Number.isFinite(Number(timeoutMs)) && Number(timeoutMs) > 0
    ? Number(timeoutMs)
    : DEFAULT_TIMEOUT_MS;

  const canCall = Boolean(enabled && subject && typeof nats?.nc?.request === 'function');

  async function callOp(op, payload) {
    if (!canCall) return null;
    try {
      const body = encoder.encode(JSON.stringify({ op, payload: payload ?? {} }));
      const msg = await nats.nc.request(subject, body, { timeout: effectiveTimeout });
      const raw = msg?.data instanceof Uint8Array
        ? decoder.decode(msg.data)
        : String(msg?.data ?? '');
      if (!raw) return null;
      const parsed = JSON.parse(raw);
      if (!parsed || parsed.ok !== true || parsed.fallback === true || !parsed.result) {
        return null;
      }
      return parsed.result;
    } catch {
      // Fail-open: timeout, no responders (Decision 2 off), or transient NATS error.
      return null;
    }
  }

  return {
    enabled: canCall,
    subject,
    callOp,
    rankCandidates: (payload) => callOp('rank_candidates', payload),
    triageFailure: (payload) => callOp('triage_failure', payload),
    triagePermission: (payload) => callOp('permission_risk', payload),
    verifyProof: (payload) => callOp('verify_proof', payload),
    classifyTier: (payload) => callOp('classify_tier', payload),
  };
}
