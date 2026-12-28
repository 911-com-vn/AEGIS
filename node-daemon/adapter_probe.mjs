// node-daemon/adapter_probe.mjs — Adapter Environment Pre-Flight Probe & Typed
// Failure Classification (Paperclip Wave 10 #19).
//
// Distinguishes non-retryable configuration defects (missing binary/auth/workdir)
// from retryable transient environment/transport failures so transient outages
// never burn the verification failure budget or permanently park a node.

export function classifyProbeFailure(errorMessage = '') {
  const msg = String(errorMessage || '').toLowerCase();
  if (!msg) {
    return { status: 'ok', failureClass: '', retryable: false };
  }
  if (msg.includes('enoent') || msg.includes('not found') || msg.includes('command not found')) {
    return { status: 'verifying', failureClass: 'config_missing_binary', retryable: false };
  }
  if (msg.includes('unauthorized') || msg.includes('not logged in') || msg.includes('api key') || msg.includes('auth')) {
    return { status: 'verifying', failureClass: 'config_missing_auth', retryable: false };
  }
  if (msg.includes('invalid workdir') || msg.includes('enotdir')) {
    return { status: 'verifying', failureClass: 'config_invalid_workdir', retryable: false };
  }
  if (msg.includes('timeout') || msg.includes('etimedout') || msg.includes('econnrefused') || msg.includes('unavailable') || msg.includes('econnreset')) {
    return { status: 'unavailable', failureClass: 'test_environment_unavailable', retryable: true };
  }
  return { status: 'verifying', failureClass: 'unclassified_runtime_failure', retryable: true };
}

/**
 * Execute an adapter pre-flight probe function and return a typed probe report.
 * @param {{ nodeId: string, engine: string, probeFn: () => Promise<void> }} opts
 */
export async function runAdapterPreflightProbe({ nodeId, engine, probeFn }) {
  const probedAt = new Date().toISOString();
  try {
    await probeFn();
    return {
      node_id: nodeId,
      engine,
      status: 'ok',
      failure_class: '',
      retryable: false,
      detail: 'preflight passed',
      probed_at: probedAt,
    };
  } catch (err) {
    const detail = err?.message ?? String(err);
    const c = classifyProbeFailure(detail);
    return {
      node_id: nodeId,
      engine,
      status: c.status,
      failure_class: c.failureClass,
      retryable: c.retryable,
      detail,
      probed_at: probedAt,
    };
  }
}
