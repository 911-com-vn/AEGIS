// node-daemon/test-fixtures/linear_adapter_test.mjs
// F8 Linear adapter unit tests (Task 4). Run with: `node --test test-fixtures/linear_adapter_test.mjs`
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createHmac } from 'node:crypto';
import {
  parseLinearWebhook,
  signatureIsValid,
  priorityTriggersPlanApproval,
} from '../linear/adapter.mjs';

const secret = 'test-secret-32-bytes-long-test!!';

test('parses a Linear issue.created payload into ticket shape', () => {
  const body = {
    action: 'Issue.created',
    type: 'Issue',
    data: {
      identifier: 'ENG-7',
      title: 'Fix login redirect',
      description: 'After login, users land on /home but should land on /dashboard.',
      priority: 1,
      branch: 'main',
      url: 'https://linear.app/x/issue/ENG-7',
    },
  };
  const ticket = parseLinearWebhook(body);
  assert.equal(ticket.id, 'ENG-7');
  assert.equal(ticket.priority, 1);
  assert.equal(ticket.title, 'Fix login redirect');
  assert.equal(ticket.body, body.data.description);
  assert.equal(ticket.baseBranch, 'main');
  assert.equal(ticket.url, 'https://linear.app/x/issue/ENG-7');
});

test('priority default to 99 when missing', () => {
  const t = parseLinearWebhook({ type: 'Issue', data: { identifier: 'X', title: 't', description: 'b' } });
  assert.equal(t.priority, 99);
});

test('throws on non-Issue event type', () => {
  assert.throws(() => parseLinearWebhook({ type: 'Comment' }), /not a Linear Issue event/);
  assert.throws(() => parseLinearWebhook(null), /not a Linear Issue event/);
});

test('HMAC signature is verified (v1, X-Linear-Signature)', () => {
  const bodyStr = JSON.stringify({ action: 'Issue.created', data: { identifier: 'ENG-8' } });
  const sig = createHmac('sha256', secret).update(bodyStr).digest('hex');
  const header = `v1=${sig}`;
  assert.equal(signatureIsValid(secret, bodyStr, header), true);
  assert.equal(signatureIsValid('wrong', bodyStr, header), false);
  assert.equal(signatureIsValid(secret, bodyStr, 'v1=deadbeef'), false);
  assert.equal(signatureIsValid(secret, bodyStr, ''), false);
});

test('priority ∈ {0,1} triggers plan approval (default threshold)', () => {
  assert.equal(priorityTriggersPlanApproval(0), true);
  assert.equal(priorityTriggersPlanApproval(1), true);
  assert.equal(priorityTriggersPlanApproval(2), false);
  assert.equal(priorityTriggersPlanApproval(99), false);
});

test('priority threshold is configurable', () => {
  assert.equal(priorityTriggersPlanApproval(3, [3, 4]), true);
  assert.equal(priorityTriggersPlanApproval(0, [3, 4]), false);
});
