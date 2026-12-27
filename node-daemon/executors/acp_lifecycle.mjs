// node-daemon/executors/acp_lifecycle.mjs — 4-phase ACP run coordinator,
// 6-slot Resource Ledger, pure runtime-reuse decision, and allowlisted
// per-phase run-log events (Paperclip Wave 1 adoption).
//
// Invariants:
//   1. Closed resource slot set: acp_runtime, staged_runtime, control_bridge,
//      agent_bridge, managed_home, staging_lease.
//   2. Fixed settlement order:
//        end_session -> settle_reuse -> stop_transport -> sync_back -> release_staging_lease
//      Errors in earlier steps are captured and never skip later cleanup steps.
//   3. Settlement ALWAYS finishes before external result reproduction.
//   4. Per-phase events carry ONLY { phase, duration_ms, outcome } from a closed
//      allowlist — never commands, paths, env values, or secrets.

export const RUN_RESOURCE_SLOTS = Object.freeze([
  'acp_runtime',
  'staged_runtime',
  'control_bridge',
  'agent_bridge',
  'managed_home',
  'staging_lease',
]);

export const RUN_LOG_PHASES = Object.freeze([
  'startup',
  'turn',
  'settlement',
  'staging_lease',
]);

const ALLOWED_SLOTS = new Set(RUN_RESOURCE_SLOTS);
const ALLOWED_PHASES = new Set(RUN_LOG_PHASES);

/**
 * Pure runtime-reuse decision executed before closing runtimes.
 * A warm runtime is eligible to be saved ONLY when a candidate exists,
 * the settlement cause permits reuse ('completed'), and no unrevoked
 * run-scoped credential would remain in the warm process.
 */
export function decideRuntimeReuse({ candidate, cause, hasUnrevokedRunToken = true } = {}) {
  if (!candidate) return 'discard';
  if (cause !== 'completed') return 'discard';
  if (hasUnrevokedRunToken) return 'discard';
  return 'save';
}

/**
 * Emit a bounded, allowlisted per-phase run-log event.
 * Never throws; never includes raw paths, commands, or identifiers.
 */
export function emitPhaseEvent(onPhaseEvent, { phase, durationMs, outcome }) {
  if (typeof onPhaseEvent !== 'function') return;
  if (!ALLOWED_PHASES.has(phase)) return;
  const safeOutcome = outcome === 'ok' ? 'ok' : 'failed';
  const safeDuration = Number.isFinite(durationMs) && durationMs >= 0 ? Math.round(durationMs) : 0;
  try {
    onPhaseEvent({
      phase,
      duration_ms: safeDuration,
      outcome: safeOutcome,
    });
  } catch {
    // A run-log write failure must never fail the run.
  }
}

async function runStep(stepName, fn, errors) {
  if (typeof fn !== 'function') return;
  try {
    await fn();
  } catch (err) {
    errors.push({ step: stepName, message: err?.message ?? String(err) });
  }
}

/**
 * Single-owner ledger for the 6 closed ACP run resources.
 * Resources enter the ledger the moment they are acquired; `settle()` claims
 * the ledger once and releases every acquired resource in deterministic order.
 */
export function createRunResourceLedger() {
  const slots = new Map();
  let settled = false;
  let settlePromise = null;
  let lastReport = null;

  return {
    acquire(slot, resource) {
      if (!ALLOWED_SLOTS.has(slot)) {
        throw new Error(`acp_lifecycle: unknown resource slot "${slot}"`);
      }
      if (settled) {
        throw new Error(`acp_lifecycle: cannot acquire "${slot}" after settlement`);
      }
      slots.set(slot, resource);
      return resource;
    },

    has(slot) {
      return slots.has(slot);
    },

    get(slot) {
      return slots.get(slot);
    },

    isSettled() {
      return settled;
    },

    /**
     * Release all acquired resources in the fixed 5-step order.
     * Note: when `deferStagingLease` is true, `release_staging_lease` is
     * skipped here so the outer coordinator can release it AFTER result
     * reproduction in its `finally` block.
     */
    settle({
      cause = 'completed',
      hasUnrevokedRunToken = true,
      onSaveReuse = null,
      deferStagingLease = false,
    } = {}) {
      if (settlePromise) return settlePromise;
      settled = true;

      settlePromise = (async () => {
        const errors = [];
        const stepsRun = [];
        const acpRuntime = slots.get('acp_runtime');
        const stagedRuntime = slots.get('staged_runtime');
        const controlBridge = slots.get('control_bridge');
        const agentBridge = slots.get('agent_bridge');
        const managedHome = slots.get('managed_home');
        const stagingLease = slots.get('staging_lease');

        // Pure reuse decision before closing anything.
        const reuseCandidate = acpRuntime?.reuseCandidate ?? null;
        const reuseDecision = decideRuntimeReuse({
          candidate: reuseCandidate,
          cause,
          hasUnrevokedRunToken,
        });

        // 1. end_session — close runtime unless transferred for warm reuse.
        if (acpRuntime && reuseDecision !== 'save') {
          stepsRun.push('end_session');
          await runStep('end_session', () => acpRuntime.close?.(), errors);
        }

        // 2. settle_reuse — transfer reuse candidate or discard staged runtime.
        stepsRun.push('settle_reuse');
        if (reuseDecision === 'save' && typeof onSaveReuse === 'function') {
          await runStep('settle_reuse', () => onSaveReuse(reuseCandidate), errors);
        } else if (stagedRuntime) {
          await runStep('settle_reuse', () => stagedRuntime.cleanup?.() ?? stagedRuntime.close?.(), errors);
        }

        // 3. stop_transport — stop both control and agent bridges in one batch.
        if (controlBridge || agentBridge) {
          stepsRun.push('stop_transport');
          await Promise.all([
            runStep('stop_transport:control_bridge', () => controlBridge?.close?.(), errors),
            runStep('stop_transport:agent_bridge', () => agentBridge?.close?.(), errors),
          ]);
        }

        // 4. sync_back — run managed-home copy-back hook.
        if (managedHome) {
          stepsRun.push('sync_back');
          await runStep('sync_back', () => managedHome.syncBack?.() ?? managedHome.close?.(), errors);
        }

        // 5. release_staging_lease — always last (unless deferred to outer finally).
        if (stagingLease && !deferStagingLease) {
          stepsRun.push('release_staging_lease');
          await runStep('release_staging_lease', () => stagingLease.release?.(), errors);
          slots.delete('staging_lease');
        }

        slots.delete('acp_runtime');
        slots.delete('staged_runtime');
        slots.delete('control_bridge');
        slots.delete('agent_bridge');
        slots.delete('managed_home');

        lastReport = { reuseDecision, stepsRun, errors };
        return lastReport;
      })();

      return settlePromise;
    },

    async releaseStagingLease() {
      const stagingLease = slots.get('staging_lease');
      if (!stagingLease) return { released: false, errors: [] };
      slots.delete('staging_lease');
      const errors = [];
      await runStep('release_staging_lease', () => stagingLease.release?.(), errors);
      return { released: true, errors };
    },

    report() {
      return lastReport;
    },
  };
}

/**
 * 4-phase ACP run coordinator:
 *   1. Startup
 *   2. Turn
 *   3. Settlement (all slots except optional outer staging_lease)
 *   4. Result reproduction (staging_lease released in finally AFTER return)
 */
export async function runACPLifecycle({
  ledger = createRunResourceLedger(),
  acquireStagingLease = null,
  startup,
  turn,
  reproduceResult = (r) => r,
  onPhaseEvent = null,
  onSaveReuse = null,
  hasUnrevokedRunToken = true,
}) {
  const leaseStart = Date.now();
  if (typeof acquireStagingLease === 'function') {
    const lease = await acquireStagingLease();
    if (lease) ledger.acquire('staging_lease', lease);
  }

  try {
    // Phase 1: Startup
    const startupStart = Date.now();
    let startupOutcome;
    try {
      startupOutcome = await startup(ledger);
      emitPhaseEvent(onPhaseEvent, {
        phase: 'startup',
        durationMs: Date.now() - startupStart,
        outcome: startupOutcome?.status === 'ready' ? 'ok' : 'failed',
      });
    } catch (err) {
      emitPhaseEvent(onPhaseEvent, {
        phase: 'startup',
        durationMs: Date.now() - startupStart,
        outcome: 'failed',
      });
      const settleStart = Date.now();
      await ledger.settle({ cause: 'startup_error', hasUnrevokedRunToken, deferStagingLease: true });
      emitPhaseEvent(onPhaseEvent, {
        phase: 'settlement',
        durationMs: Date.now() - settleStart,
        outcome: 'ok',
      });
      throw err;
    }

    if (startupOutcome?.status === 'settle') {
      const settleStart = Date.now();
      const report = await ledger.settle({
        cause: startupOutcome.cause ?? 'startup_failed',
        hasUnrevokedRunToken,
        deferStagingLease: true,
      });
      emitPhaseEvent(onPhaseEvent, {
        phase: 'settlement',
        durationMs: Date.now() - settleStart,
        outcome: report.errors.length === 0 ? 'ok' : 'failed',
      });
      return reproduceResult(startupOutcome.result, report);
    }

    // Phase 2: Turn (never rejects by contract; fallback catch still settles safely)
    const turnStart = Date.now();
    let turnOutcome;
    let turnCause = 'completed';
    try {
      turnOutcome = await turn(startupOutcome?.context, ledger);
      if (turnOutcome?.ok === false) turnCause = turnOutcome.cause ?? 'failed';
      emitPhaseEvent(onPhaseEvent, {
        phase: 'turn',
        durationMs: Date.now() - turnStart,
        outcome: turnOutcome?.ok === false ? 'failed' : 'ok',
      });
    } catch (err) {
      turnCause = 'failed';
      turnOutcome = { ok: false, error: err?.message ?? String(err) };
      emitPhaseEvent(onPhaseEvent, {
        phase: 'turn',
        durationMs: Date.now() - turnStart,
        outcome: 'failed',
      });
    }

    // Phase 3: Settlement (always completes BEFORE result reproduction)
    const settleStart = Date.now();
    const report = await ledger.settle({
      cause: turnCause,
      hasUnrevokedRunToken,
      onSaveReuse,
      deferStagingLease: true,
    });
    emitPhaseEvent(onPhaseEvent, {
      phase: 'settlement',
      durationMs: Date.now() - settleStart,
      outcome: report.errors.length === 0 ? 'ok' : 'failed',
    });

    // Phase 4: Result reproduction
    return reproduceResult(turnOutcome, report);
  } finally {
    const res = await ledger.releaseStagingLease();
    if (res.released) {
      emitPhaseEvent(onPhaseEvent, {
        phase: 'staging_lease',
        durationMs: Date.now() - leaseStart,
        outcome: res.errors.length === 0 ? 'ok' : 'failed',
      });
    }
  }
}
