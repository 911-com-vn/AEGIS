// node-daemon/interceptors/tool_hook_gate.mjs — F17-Δ8 #53:
// Fail-open plugin tool hook gate (6s timeout, returns {} on timeout/error).

export const TOOL_HOOK_TIMEOUT_MS = 6000;

export async function runToolHookFailOpen(fn, timeoutMs = TOOL_HOOK_TIMEOUT_MS) {
  let timer;
  try {
    const res = await Promise.race([
      Promise.resolve().then(fn),
      new Promise((_, reject) => {
        timer = setTimeout(() => reject(new Error('tool_hook_timeout')), timeoutMs);
        if (typeof timer.unref === 'function') timer.unref();
      }),
    ]);
    return res && typeof res === 'object' ? res : {};
  } catch {
    return {};
  } finally {
    if (timer) clearTimeout(timer);
  }
}
