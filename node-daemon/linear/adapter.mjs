// node-daemon/linear/adapter.mjs — F8 Linear webhook payload parser + HMAC verify
//
// Contract: parses Linear-style webhook bodies into the ticket shape
// consumed by node-daemon/executors/sdlc.mjs. Verification follows the
// same v1=`v1=<hex>` convention as F5 /approval/notifier.go so the
// gateway's existing WebhookVerifier is reusable on the inbound side.

import { createHmac, timingSafeEqual } from 'node:crypto';

/**
 * parseLinearWebhook(body) → ticket shape consumed by the orchestrator.
 * Throws if body is not a Linear Issue event.
 */
export function parseLinearWebhook(body) {
  if (!body || body.type !== 'Issue') {
    throw new Error('not a Linear Issue event');
  }
  const d = body.data ?? {};
  return {
    id: d.identifier ?? '',
    title: d.title ?? '',
    body: d.description ?? '',
    priority: typeof d.priority === 'number' ? d.priority : 99,
    baseBranch: d.branch ?? 'main',
    url: d.url ?? '',
    workspaceId: 'ws_default', // F8.1: derive from data.team.key
  };
}

/**
 * signatureIsValid(secret, body, header) — F5-style v1=`v1=<hex>` HMAC-SHA256.
 * Constant-time compare on the hex bytes.
 */
export function signatureIsValid(secret, body, header) {
  if (typeof header !== 'string' || !header.startsWith('v1=')) return false;
  const provided = header.slice(3);
  const expected = createHmac('sha256', secret).update(body).digest('hex');
  if (provided.length !== expected.length) return false;
  try {
    return timingSafeEqual(
      Buffer.from(provided, 'hex'),
      Buffer.from(expected, 'hex'),
    );
  } catch {
    return false;
  }
}

/**
 * priorityTriggersPlanApproval(priority, [t]) → boolean — true when
 * priority is in the configured threshold list (default [0,1]).
 */
export function priorityTriggersPlanApproval(priority, threshold = [0, 1]) {
  return threshold.includes(priority);
}
