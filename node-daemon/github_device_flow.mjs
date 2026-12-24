// node-daemon/github_device_flow.mjs — F17-Δ9 #49:
// GitHub Device Flow state helper for headless nodes without a browser.

export function evaluateDevicePollResponse(resp, currentIntervalSec = 5) {
  if (resp?.access_token) return { state: 'complete', token: resp.access_token, nextIntervalSec: 0 };
  if (resp?.error === 'slow_down') return { state: 'pending', nextIntervalSec: currentIntervalSec + 5 };
  if (resp?.error === 'authorization_pending') return { state: 'pending', nextIntervalSec: currentIntervalSec };
  return { state: 'failed', error: resp?.error_description || resp?.error || 'device_flow_failed', nextIntervalSec: 0 };
}
