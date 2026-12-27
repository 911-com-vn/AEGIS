// node-daemon/eof_classify.mjs — classify host/ACP EOF events into terminal
// run statuses so non-zero exit codes and cancelled runs (130) never get
// misreported as COMPLETED/DONE.

/**
 * @param {{ code?: number|null, error?: string, cancelled?: boolean }} input
 * @returns {{ type: 'completed'|'cancelled'|'failed', status: 'COMPLETED'|'CANCELLED'|'FAILED', exitCode: number, recordSuccess: boolean, recordFailure: boolean, error?: string }}
 */
export function classifyHostEof({ code = 0, error = '', cancelled = false } = {}) {
  const exitCode = typeof code === 'number' && Number.isFinite(code) ? code : 0;
  if (cancelled || exitCode === 130) {
    return {
      type: 'cancelled',
      status: 'CANCELLED',
      exitCode,
      recordSuccess: false,
      recordFailure: false,
    };
  }
  if (exitCode !== 0) {
    return {
      type: 'failed',
      status: 'FAILED',
      exitCode,
      recordSuccess: false,
      recordFailure: true,
      error: error || `process exited with code ${exitCode}`,
    };
  }
  return {
    type: 'completed',
    status: 'COMPLETED',
    exitCode: 0,
    recordSuccess: true,
    recordFailure: false,
  };
}
