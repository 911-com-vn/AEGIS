#!/usr/bin/env node
// Checks a factory against a running AEGIS with real agents.
//
//   node scripts/factory-smoke.mjs --repo owner/name            # dry run, costs nothing
//   node scripts/factory-smoke.mjs --repo owner/name --run      # runs one work item
//
// Options: --gateway http://127.0.0.1:8443, --template issue-triage, --engine (instead of the template's),
// --workspace ws_default, --budget 1 (USD), --title, --body, --timeout 1800 (s).
// AEGIS_TOKEN is the bearer token; without it the dev-auth endpoint is used
// (gateway started with AEGIS_DEV_AUTH=1).
import { parseArgs } from 'node:util';

const { values: opt } = parseArgs({
  options: {
    repo: { type: 'string' },
    run: { type: 'boolean', default: false },
    gateway: { type: 'string', default: 'http://127.0.0.1:8443' },
    engine: { type: 'string' },
    template: { type: 'string', default: 'issue-triage' },
    workspace: { type: 'string', default: 'ws_default' },
    budget: { type: 'string', default: '1' },
    title: { type: 'string', default: 'Smoke check' },
    body: { type: 'string', default: 'Add one sentence to the README saying how to run the tests.' },
    timeout: { type: 'string', default: '1800' },
  },
});

function fail(message) {
  console.error(`FAIL: ${message}`);
  process.exit(1);
}

if (!/^[^/\s]+\/[^/\s]+$/.test(opt.repo ?? '')) fail('--repo owner/name is required');

let token = process.env.AEGIS_TOKEN;

async function api(method, path, body) {
  const res = await fetch(new URL(path, opt.gateway), {
    method,
    headers: {
      ...(token ? { authorization: `Bearer ${token}` } : {}),
      ...(body ? { 'content-type': 'application/json' } : {}),
    },
    body: body ? JSON.stringify(body) : undefined,
  });
  const text = await res.text();
  if (!res.ok) fail(`${method} ${path}: ${res.status} ${text.slice(0, 500)}`);
  return text ? JSON.parse(text) : {};
}

token ||= (await api('POST', '/api/dev-auth/token')).token;

const alias = `smoke-${Date.now().toString(36)}`;
const created = await api('POST', '/api/v1/factories', {
  workspace_id: opt.workspace, name: alias, alias, source: 'managed',
  template: opt.template, repository: opt.repo,
});
const factory = created.factory.id;
console.log(`factory ${factory} from template ${opt.template}`);

if (opt.engine) {
  if (!/^[a-z0-9_-]+$/.test(opt.engine)) fail('--engine takes an engine name');
  const defs = await api('GET', `/api/v1/factories/${factory}/definitions?include=files&limit=1`);
  const files = defs.items[0].files.map((f) => ({
    path: f.path, content: f.content.replace(/^(\s*engine:\s*)\S+$/gm, `$1${opt.engine}`),
  }));
  await api('POST', `/api/v1/factories/${factory}/definitions/apply`, { source: 'managed', files });
}

const { plan } = await api('POST', `/api/v1/factories/${factory}/dry-run`, {});
for (const s of plan.stages.filter((s) => s.agent)) console.log(`  stage ${s.path}: ${s.agent.engine} ${s.agent.model ?? ''}`.trimEnd());
for (const w of plan.warnings) console.log(`  warning: ${w}`);
if (plan.warnings.length) fail('the dry run has warnings; fix them before spending on a run');
if (!opt.run) {
  console.log('dry run ok. Add --run to run one work item with real agents.');
  process.exit(0);
}

// The title is unique so the runs of this work item can be told apart below.
const title = `${opt.title} ${alias}`;
const item = await api('POST', `/api/v1/factories/${factory}/work-items`, {
  title, body: opt.body, budget_usd: Number(opt.budget),
});
const id = item.id ?? item.work_item?.id;
console.log(`work item ${id}`);

const stops = ['done', 'failed', 'blocked', 'cancelled', 'awaiting_human', 'awaiting_gate'];
const deadline = Date.now() + Number(opt.timeout) * 1000;
let state, seen = 0;
while (!stops.includes(state)) {
  if (Date.now() > deadline) fail(`still ${state} after ${opt.timeout}s; see the work item ${id}`);
  await new Promise((r) => setTimeout(r, 2000));
  const got = await api('GET', `/api/v1/work-items/${id}`);
  const work = got.work_item ?? got;
  state = work.state;
  const all = await api('GET', `/api/v1/work-items/${id}/events`);
  const events = all.items ?? all.events ?? [];
  for (const e of events.slice(seen)) {
    const p = e.payload ?? {};
    console.log(`  ${e.type} ${p.stage ?? ''} ${p.to_state ?? ''} ${p.reason ?? ''} ${p.summary ?? ''}`.trimEnd());
  }
  seen = events.length;
}

const all = await api('GET', `/api/v1/work-items/${id}/events`);
const stages = (all.items ?? all.events ?? []).filter((e) => e.type === 'stage.started').length;
const runList = await api('GET', '/api/v1/runs');
const runs = (runList.items ?? []).filter((r) => r.prompt_preview?.endsWith(`] ${title}`));

console.log(`state: ${state}`);
console.log(`stage runs: ${stages}, all runs: ${runs.length || 'unknown'}`);
// A run that is not a stage is a foreman turn: the data rules did not decide.
if (runs.length > stages) console.log('note: the foreman was asked; an agent did not report an output the blueprint routes on');
if (state === 'awaiting_gate') console.log('waiting at a gate: approve it in the console to continue');
else if (state !== 'done') fail(`the work item ended ${state}`);
console.log('ok');
