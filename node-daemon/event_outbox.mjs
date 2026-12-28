// node-daemon/event_outbox.mjs - deliver run events to NATS, in order, once
// NATS is there.
//
// While NATS answers, events go straight out. When one fails, it and everything
// after it go to a file on disk instead, and are sent from there, oldest first,
// as soon as NATS answers again. A run that ends during an outage is therefore
// reported when the outage is over, after its own output.
//
// An event can be sent twice, when NATS stored it but the reply was lost. Its
// event_id is the message ID, so the stream keeps one copy; after more than the
// stream's two minutes, the gateway skips the second one.
//
// The gateway ignores what a run reports after its end, so the event that ends a
// run is only sent once everything before it is confirmed.

import { appendFileSync, closeSync, existsSync, fstatSync, mkdirSync, openSync, readSync, statSync, truncateSync } from 'node:fs';
import { dirname } from 'node:path';

const FINAL = /\.(completed|failed|cancelled)$/;
// The message ID travels as a header, which counts towards the size limit.
const HEADER_BYTES = 512;
// Sending again cannot help with these; anything else may pass.
const REFUSED = new Set(['InvalidArgumentError', 'InvalidSubjectError']);

/** The event with its long fields cut, so that it fits; undefined if it cannot. */
function shorten(raw, maxBytes) {
  let ev;
  try { ev = JSON.parse(raw); } catch { return undefined; }
  for (const keep of [64 * 1024, 4 * 1024, 200]) {
    const short = JSON.stringify(ev, (key, v) => {
      if (typeof v === 'string' && v.length > keep) return `${v.slice(0, keep)} [cut]`;
      if (key && v && typeof v === 'object' && JSON.stringify(v).length > keep) return undefined;
      return v;
    });
    if (Buffer.byteLength(short) <= maxBytes) return short;
  }
  return undefined;
}

function parseRecord(line) {
  let rec;
  try { rec = JSON.parse(line); } catch { return null; }
  if (typeof rec?.subject !== 'string' || !rec.subject) return null;
  return { subject: rec.subject, raw: typeof rec.raw === 'string' ? rec.raw : JSON.stringify(rec) };
}

function eventID(raw) {
  try {
    const id = JSON.parse(raw).event_id;
    return typeof id === 'string' && id ? id : undefined;
  } catch { return undefined; }
}

/** Read whole lines from offset; longer than chunkBytes only for one long line. */
function readLines(path, offset, chunkBytes) {
  const fd = openSync(path, 'r');
  try {
    const left = fstatSync(fd).size - offset;
    for (let want = Math.min(left, chunkBytes); want > 0; want = Math.min(left, want * 2)) {
      const buf = Buffer.alloc(want);
      const n = readSync(fd, buf, 0, want, offset);
      const end = buf.subarray(0, n).lastIndexOf(10) + 1;
      if (end > 0) return { lines: buf.toString('utf8', 0, end).split('\n'), next: offset + end };
      if (want === left) break;
    }
    return { lines: [], next: offset + left };
  } finally {
    closeSync(fd);
  }
}

/**
 * @param {{
 *   path: string,
 *   client: () => ({publish: (subject: string, raw: string, opts?: {msgID?: string}) => Promise<void>, connected: () => boolean, maxPayload: () => number}|undefined),
 *   retryMs?: number, maxBytes?: number, chunkBytes?: number, log?: (m: string) => void,
 * }} opts client returns undefined until NATS was reached for the first time;
 *   above maxBytes on disk only the events that end a run are still kept.
 */
export function createEventOutbox({ path, client, retryMs = 2_000, maxBytes = 256 * 1024 * 1024, chunkBytes = 256 * 1024, log = console.warn }) {
  const inFlight = new Set(); // sent directly, not yet confirmed, in order
  let stalled = false; // events go to disk
  let sending = false;
  let offset = 0; // what of the file was delivered
  let dropped = 0;
  let torn = false; // the last write may have left half a line
  let timer = null;
  let dirReady = false;

  const statSize = () => (existsSync(path) ? statSync(path).size : 0);
  // Track current on-disk file size in memory so stalled store() avoids
  // calling existsSync + statSync + mkdirSync on every single stdout event.
  let fileBytes = statSize();

  const store = (items) => {
    let bytes = fileBytes - offset;
    let out = '';
    for (const { subject, raw } of items) {
      const line = JSON.stringify({ subject, raw }) + '\n';
      const lineBytes = Buffer.byteLength(line, 'utf8');
      if (bytes + lineBytes > maxBytes && !FINAL.test(subject)) {
        if (dropped === 0) log(`aegis-node: ${path} is full, dropping run output until NATS is back`);
        dropped += 1;
        continue;
      }
      bytes += lineBytes;
      out += line;
    }
    if (!out) return;
    const payload = torn ? `\n${out}` : out;
    try {
      if (!dirReady) {
        mkdirSync(dirname(path), { recursive: true, mode: 0o700 });
        dirReady = true;
      }
      appendFileSync(path, payload, { encoding: 'utf8', mode: 0o600 });
      fileBytes += Buffer.byteLength(payload, 'utf8');
      torn = false;
    } catch (err) {
      dirReady = false;
      fileBytes = statSize();
      torn = true;
      log(`aegis-node: run events lost, cannot write ${path}: ${err?.message ?? err}`);
    }
  };

  const publish = async ({ subject, raw }) => {
    const c = client();
    if (!c?.connected()) throw new Error('not connected to NATS');
    // What NATS will never take must not hold up everything behind it.
    const max = c.maxPayload() - HEADER_BYTES;
    let body = raw;
    if (Buffer.byteLength(raw) > max) {
      body = FINAL.test(subject) ? shorten(raw, max) : undefined;
      log(`aegis-node: ${body ? 'shortening' : 'dropping'} an event larger than NATS accepts: ${subject}`);
      if (!body) return;
    }
    try {
      await c.publish(subject, body, { msgID: eventID(raw) });
    } catch (err) {
      if (!REFUSED.has(err?.name)) throw err;
      log(`aegis-node: dropping an event NATS refuses: ${subject}: ${err.message}`);
    }
  };

  // Send in order, holding back each end of a run until all before it is confirmed.
  const publishAll = async (items) => {
    let batch = [];
    const flush = async () => {
      const results = await Promise.allSettled(batch.map(publish));
      batch = [];
      const failed = results.find((r) => r.status === 'rejected');
      if (failed) throw failed.reason;
    };
    for (const item of items) {
      if (FINAL.test(item.subject)) await flush();
      batch.push(item);
    }
    await flush();
  };

  const later = () => {
    if (timer) return;
    timer = setTimeout(() => { timer = null; void drain(); }, retryMs);
  };

  // Send what is on disk. Ends with the outbox direct again, or a retry planned.
  const drain = async () => {
    if (sending || !stalled) return;
    if (!client()?.connected()) { later(); return; }
    sending = true;
    let sent = 0;
    try {
      while (offset < statSize()) {
        const { lines, next } = readLines(path, offset, chunkBytes);
        const items = lines.map(parseRecord).filter(Boolean);
        await publishAll(items);
        sent += items.length;
        offset = next;
      }
      // Nothing ran since the size was read, so no event can be cut off here.
      if (offset > 0) truncateSync(path, 0);
      offset = 0;
      fileBytes = 0;
      stalled = false;
      if (sent > 0) log(`aegis-node: sent ${sent} run event(s) kept while NATS was away`);
      if (dropped > 0) log(`aegis-node: ${dropped} run event(s) were dropped, the file was full`);
      dropped = 0;
    } catch (err) {
      log(`aegis-node: sending kept run events failed, will retry: ${err?.message ?? err}`);
      later();
    } finally {
      sending = false;
    }
  };

  // Everything unconfirmed goes to disk before anything newer does.
  const stall = (reason) => {
    if (stalled) return;
    stalled = true;
    log(`aegis-node: keeping run events on disk: ${reason}`);
    persist();
    later();
  };

  const persist = () => {
    const items = [...inFlight];
    inFlight.clear();
    store(items);
  };

  if (fileBytes > 0) {
    // Left by an earlier daemon; its last line may be cut short.
    torn = true;
    stalled = true;
    later();
  }

  return {
    /** Hand over one serialized event. Never throws. */
    send(subject, raw) {
      if (typeof subject !== 'string' || !subject) return;
      const item = { subject, raw };
      if (stalled) { store([item]); return; }
      inFlight.add(item);
      if (!client()?.connected()) { stall('not connected to NATS'); return; }
      const before = FINAL.test(subject) ? [...inFlight].map((i) => i.done).filter(Boolean) : [];
      item.done = (async () => {
        try {
          if (before.length > 0) await Promise.all(before);
          // Gone if something before it failed: then it is on disk.
          if (inFlight.has(item)) await publish(item);
          inFlight.delete(item);
        } catch (err) {
          if (inFlight.has(item)) stall(err?.message ?? err);
        }
      })();
    },
    /** Send what is on disk now instead of at the next retry. */
    drain,
    /** Write unconfirmed events to disk. Synchronous, for process exit. */
    persist,
  };
}
