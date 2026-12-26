// node-daemon/cancel_catchup.mjs - read the run cancels a node missed.
//
// Cancels are plain NATS messages, so a node that is disconnected when one is
// sent never hears it, and its agent keeps working. The same messages are kept
// in the run event stream: after every reconnect, read those sent meanwhile.

import { DeliverPolicy } from '@nats-io/jetstream';

export const CANCEL_SUBJECT = 'aegis.v1.*.run.cancel';

/**
 * @param {{jsm: object, js: object, onCancel: (runId: string) => void}} deps
 * @returns {Promise<{run: () => Promise<number>}>} run() delivers the cancels
 *   sent since the last complete run, or since creation; repeats are possible.
 */
export async function createCancelCatchup({ jsm, js, onCancel }) {
  const stream = await jsm.streams.find(CANCEL_SUBJECT);
  const lastSeq = async () => (await jsm.streams.info(stream)).state.last_seq;
  let next = (await lastSeq()) + 1;

  return {
    async run() {
      const last = await lastSeq();
      // The stream was deleted and made anew: everything in it is unread.
      if (last < next - 1) next = 1;
      if (last < next) return 0;
      const consumer = await js.consumers.get(stream, {
        filter_subjects: CANCEL_SUBJECT,
        deliver_policy: DeliverPolicy.StartSequence,
        opt_start_seq: next,
      });
      const total = (await consumer.info()).num_pending;
      let read = 0;
      while (read < total) {
        const before = read;
        const batch = await consumer.fetch({ max_messages: Math.min(total - read, 500), expires: 5_000 });
        for await (const msg of batch) {
          read += 1;
          onCancel(msg.string().trim());
        }
        if (read === before) throw new Error(`read ${read} of ${total} missed cancels`);
      }
      await consumer.delete().catch(() => {});
      next = last + 1;
      return read;
    },
  };
}

/**
 * Run the catch-up after every reconnect, and again until it succeeds.
 * @param {{nc: object, catchup: {run: () => Promise<number>}, retryMs?: number, log?: (m: string) => void}} opts
 */
export async function catchUpOnReconnect({ nc, catchup, retryMs = 2_000, log = console.warn }) {
  let wanted = false;
  let busy = false;
  const work = async () => {
    if (busy) return;
    busy = true;
    while (wanted && !nc.isClosed()) {
      wanted = false;
      try {
        const n = await catchup.run();
        if (n > 0) log(`aegis-node: read ${n} run cancel(s) sent while disconnected`);
      } catch (err) {
        wanted = true;
        log(`aegis-node: reading missed cancels failed, will retry: ${err?.message ?? err}`);
        await new Promise((resolve) => { setTimeout(resolve, retryMs).unref?.(); });
      }
    }
    busy = false;
  };
  for await (const s of nc.status()) {
    if (s.type === 'disconnect') log('aegis-node: NATS connection lost, reconnecting');
    if (s.type !== 'reconnect') continue;
    log('aegis-node: NATS reconnected');
    wanted = true;
    void work();
  }
}
