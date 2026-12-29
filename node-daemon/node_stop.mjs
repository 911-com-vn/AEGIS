// node-daemon/node_stop.mjs - the gateway asks whether a run is really over here.
//
// A cancel (run_cancel.mjs) is told once and nobody answers it. The gateway
// writes down every stop it began and repeats this question until the answer is
// `gone`: no process and no container of the run is left, and the checkouts of a
// work item that has moved to another node are dropped.

const RUN = /^[A-Za-z0-9_-]{1,128}$/;

export const stopSubject = (nodeId) => `aegis.v1.node.${nodeId}.stop`;

/**
 * @param {{cancel: (runId: string) => string, holds: (runId: string) => boolean,
 *   removeContainers: (runId: string) => Promise<boolean>,
 *   drop: (workItemId: string, generation: number) => Promise<void>}} deps
 */
export function createStopHandler({ cancel, holds, removeContainers, drop }) {
  return async (request) => {
    try {
      const { run_id: runId, work_item_id: item, generation } = request ?? {};
      if (!RUN.test(runId ?? '')) throw new Error('invalid run_id');
      if (holds(runId)) {
        cancel(runId);
        return { state: 'stopping' };
      }
      if (!(await removeContainers(runId))) return { state: 'stopping' };
      if (item && generation > 1) await drop(item, generation);
      return { state: 'gone' };
    } catch (err) {
      return { error: String(err?.message ?? err).slice(0, 300) };
    }
  };
}
