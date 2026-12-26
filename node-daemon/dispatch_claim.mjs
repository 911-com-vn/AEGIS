// node-daemon/dispatch_claim.mjs - ask the gateway for a run before starting it.
//
// The gateway gives a run to another node when this one does not answer in time.
// A dispatch can arrive after that, so its arrival alone does not mean "start".
// The protocol is described in internal/queue/confirm.go.

// The gateway answers for an hour (confirmKeep). A run it granted and never hears
// from is marked orphaned after that (cmd/gatewayd/wire_orphans.go).
const CLAIM_FOR_MS = 60 * 60_000;

const sleep = (ms) => new Promise((resolve) => { setTimeout(resolve, ms); });

/**
 * Ask until answered: once the gateway has said "go" it counts on this node,
 * even if the answer was lost on the way.
 * @param {{nc: object, reply: string, forMs?: number, retryMs?: number, timeoutMs?: number}} opts
 * @returns {Promise<boolean>} whether to start the run
 */
export async function claimDispatch({ nc, reply, forMs = CLAIM_FOR_MS, retryMs = 1_000, timeoutMs = 5_000 }) {
  const end = Date.now() + forMs;
  for (;;) {
    try {
      const answer = await nc.request(reply, JSON.stringify({ claim: true }), { timeout: timeoutMs });
      return answer.string() === 'go';
    } catch { /* disconnected, or no answer yet */ }
    if (Date.now() + retryMs >= end || nc.isClosed()) return false;
    await sleep(retryMs);
  }
}

/** Tell the gateway at once that this node will not start the run. */
export function refuseDispatch({ nc, reply, reason }) {
  if (reply) nc.publish(reply, JSON.stringify({ refuse: reason }));
}
