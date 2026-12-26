import { test } from 'node:test';
import assert from 'node:assert/strict';
import { claimDispatch, refuseDispatch } from '../dispatch_claim.mjs';

const nats = (...answers) => {
  const nc = { asked: 0, published: [], isClosed: () => false };
  nc.request = async (subject, data) => {
    assert.equal(subject, '_INBOX.x.1');
    assert.deepEqual(JSON.parse(data), { claim: true });
    nc.asked += 1;
    const a = answers.shift();
    if (!a) throw new Error('timeout');
    return { string: () => a };
  };
  nc.publish = (...m) => nc.published.push(m);
  return nc;
};
const reply = '_INBOX.x.1';

test('a run starts only on "go"', async () => {
  assert.equal(await claimDispatch({ nc: nats('go'), reply }), true);
  assert.equal(await claimDispatch({ nc: nats('no'), reply }), false);
});

test('the question is repeated until it is answered', async () => {
  const nc = nats(null, null, 'go');
  assert.equal(await claimDispatch({ nc, reply, retryMs: 1 }), true);
  assert.equal(nc.asked, 3);
});

test('without an answer the run does not start', async () => {
  assert.equal(await claimDispatch({ nc: nats(), reply, retryMs: 2, forMs: 20 }), false);
});

test('a refusal is sent only to a gateway that waits', () => {
  const nc = nats();
  refuseDispatch({ nc, reply: undefined, reason: 'standby' });
  assert.equal(nc.published.length, 0);
  refuseDispatch({ nc, reply, reason: 'standby' });
  assert.deepEqual(nc.published, [[reply, '{"refuse":"standby"}']]);
});
