import test from 'node:test';
import assert from 'node:assert/strict';
import {
  createACPToolFailureAdvisor,
  evaluateACPProofGate,
  selectDynamicACPConfig,
  triageACPPermissionRisk,
} from '../executors/acp_decision_middleware.mjs';

test('selectDynamicACPConfig downgrades effort/model only at >=0.90 confidence and never overrides pinned model', async () => {
  const sessionSetup = {
    configOptions: [
      { id: 'model', category: 'model', currentValue: 'opus', options: [{ value: 'opus' }, { value: 'haiku' }] },
      { id: 'effort', category: 'thought_level', currentValue: 'high', options: [{ value: 'low' }, { value: 'medium' }, { value: 'high' }] },
    ],
  };

  const clientHighConf = {
    enabled: true,
    async classifyTier() {
      return { tier: 'easy', confidence: 0.94, confident_downgrade: true };
    },
  };

  // Pinned model MUST NOT be overridden.
  const pinned = await selectDynamicACPConfig({
    decisionClient: clientHighConf,
    prompt: 'fix typo',
    sessionSetup,
    requestedModel: 'opus',
    enabled: true,
    tierMap: { easy: 'haiku' },
  });
  assert.equal(pinned, null);

  // Unpinned model with >=0.90 confidence selects low effort + mapped model.
  const picked = await selectDynamicACPConfig({
    decisionClient: clientHighConf,
    prompt: 'fix typo',
    sessionSetup,
    requestedModel: '',
    enabled: true,
    tierMap: { easy: 'haiku' },
  });
  assert.equal(picked.tier, 'easy');
  assert.equal(picked.effortValue, 'low');
  assert.equal(picked.modelValue, 'haiku');

  // Low confidence (<0.90) refuses downgrade.
  const clientLowConf = {
    enabled: true,
    async classifyTier() {
      return { tier: 'easy', confidence: 0.82, confident_downgrade: false };
    },
  };
  assert.equal(await selectDynamicACPConfig({ decisionClient: clientLowConf, prompt: 'x', sessionSetup, enabled: true }), null);
});

test('triageACPPermissionRisk returns destructive escalation metadata', async () => {
  const client = {
    enabled: true,
    async triagePermission() {
      return { risk_level: 'destructive', urgent: true, confidence: 0.96 };
    },
  };
  const res = await triageACPPermissionRisk({
    decisionClient: client,
    params: { toolCall: { title: 'rm -rf /data', kind: 'execute', rawInput: { cmd: 'rm -rf /data' } } },
  });
  assert.equal(res.riskLevel, 'destructive');
  assert.equal(res.urgent, true);
});

test('createACPToolFailureAdvisor steers on code bug and aborts early on high-conf infra failure', async () => {
  let mode = 'steer';
  const client = {
    enabled: true,
    async triageFailure() {
      if (mode === 'abort') {
        return { category: 'infra_env_error', abort_early: true, confidence: 0.95, hint: 'Disk full on worker host.' };
      }
      return { category: 'agent_code_bug', abort_early: false, confidence: 0.88, hint: 'Fix nil pointer dereference.' };
    },
  };

  const advisor = createACPToolFailureAdvisor({ decisionClient: client, consecutiveThreshold: 2 });
  // 1st failure does not call Decision 2 yet.
  assert.equal(await advisor.onToolUpdate({ status: 'failed', title: 'go test', rawOutput: 'panic' }), null);
  // 2nd consecutive failure triggers steer advice.
  const steer = await advisor.onToolUpdate({ status: 'failed', title: 'go test', rawOutput: 'panic' });
  assert.equal(steer.action, 'steer');
  assert.match(steer.message, /agent_code_bug/);

  // Completed call resets consecutive counter.
  assert.equal(await advisor.onToolUpdate({ status: 'completed', title: 'go test' }), null);

  // High-confidence infra failure triggers early abort on 2nd consecutive failure.
  mode = 'abort';
  assert.equal(await advisor.onToolUpdate({ status: 'failed', title: 'docker', rawOutput: 'no space left' }), null);
  const abort = await advisor.onToolUpdate({ status: 'failed', title: 'docker', rawOutput: 'no space left' });
  assert.equal(abort.action, 'abort');
  assert.match(abort.reason, /infra_env_error/);
});

test('evaluateACPProofGate triggers at most 1 follow-up turn when proof missing at >=0.90 confidence', async () => {
  const client = {
    enabled: true,
    async verifyProof() {
      return { needs_followup: true, reason: 'missing_proof_or_unverified_fix', confidence: 0.93, proof_matches_task: 0.15 };
    },
  };

  // Non-implement stage (e.g. review) skips proof gate.
  assert.equal(await evaluateACPProofGate({ decisionClient: client, enabled: true, stage: 'review', taskSummary: 'review PR' }), null);

  // Implement stage triggers 1 follow-up prompt.
  const gate = await evaluateACPProofGate({
    decisionClient: client,
    enabled: true,
    stage: 'implement',
    taskSummary: 'fix UTF-8 bug with regression test',
    diffStat: '1 file changed',
    answerText: 'done',
    retriesUsed: 0,
    maxRetries: 1,
  });
  assert.equal(gate.reason, 'missing_proof_or_unverified_fix');
  assert.match(gate.followupPrompt, /AEGIS Proof Gate/);

  // 2nd retry blocked by maxRetries=1 cap.
  assert.equal(await evaluateACPProofGate({
    decisionClient: client,
    enabled: true,
    stage: 'implement',
    taskSummary: 'fix UTF-8 bug',
    retriesUsed: 1,
    maxRetries: 1,
  }), null);
});
