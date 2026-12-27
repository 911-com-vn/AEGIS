// tests/qa/f18_f20_contract_gate.mjs
//
// QA static acceptance gate for F18 / F19 / F20 (specs updated 2026-12-22, c5741c6).
// Checks only what can be proven without Postgres/NATS/Docker: migration shape,
// load-bearing rule artifacts, x-aegis registry keys, source-level guardrails,
// route/MCP/console/daemon presence. Dynamic behavior is covered by the
// acceptance plan docs/qa/F18-F20-qa-acceptance-plan.md.
//
// Usage: node tests/qa/f18_f20_contract_gate.mjs
// Exit code 0 only when no FAIL remains (WARN does not fail the gate).

import { readFileSync, existsSync, readdirSync, statSync } from 'node:fs';
import { createHash } from 'node:crypto';
import { join, dirname, relative } from 'node:path';
import { fileURLToPath } from 'node:url';

const HERE = dirname(fileURLToPath(import.meta.url));
const REPO = join(HERE, '..', '..');

let nPass = 0;
let nWarn = 0;
const failures = [];
const warnings = [];

function section(title) {
  console.log('\n== ' + title + ' ==');
}
function ok(name, cond, detail = '') {
  if (cond) {
    nPass++;
    console.log('PASS  ' + name);
  } else {
    failures.push(name + (detail ? ' :: ' + detail : ''));
    console.log('FAIL  ' + name + (detail ? ' :: ' + detail : ''));
  }
}
function warn(name, detail = '') {
  nWarn++;
  warnings.push(name + (detail ? ' :: ' + detail : ''));
  console.log('WARN  ' + name + (detail ? ' :: ' + detail : ''));
}
function read(rel) {
  const p = join(REPO, rel);
  return existsSync(p) ? readFileSync(p, 'utf8') : null;
}
function exists(rel) {
  return existsSync(join(REPO, rel));
}
function listFiles(relDir, filter = () => true) {
  const abs = join(REPO, relDir);
  if (!existsSync(abs)) return [];
  const out = [];
  const walk = (d) => {
    for (const ent of readdirSync(d, { withFileTypes: true })) {
      const p = join(d, ent.name);
      if (ent.isDirectory()) walk(p);
      else if (filter(p)) out.push(p);
    }
  };
  walk(abs);
  return out;
}
function sha256(buf) {
  return createHash('sha256').update(buf).digest('hex');
}
function stripSqlComments(sql) {
  return sql.replace(/\/\*[\s\S]*?\*\//g, '').replace(/--[^\n]*/g, '');
}
function countMatches(text, re) {
  const m = text.match(re);
  return m ? m.length : 0;
}
function tablesIn(sql) {
  const set = new Set();
  const re = /create\s+table\s+(?:if\s+not\s+exists\s+)?([a-z_][a-z0-9_]*)/gi;
  let m;
  while ((m = re.exec(sql)) !== null) set.add(m[1].toLowerCase());
  return set;
}

// ---------------------------------------------------------------------------
section('G0.1 — Migration static contract (R7)');
// ---------------------------------------------------------------------------

const LEGACY_HASHES = {
  'db/migrations/0015_automations.sql': 'e7cfc3e87c389dff8775f3b20bc1f44fa34995229d4836720d91307e07abc256',
  'db/migrations/0015_run_state_card.sql': '6c8094d004e94af0195878e242872d82a020cff884892a9a33a60c94fbc41977',
  'db/migrations/0016_factories.sql': 'd2d9d765460476d60a65e8afb7aad742c926d41500cabf154d35d3dad87aa588',
  'db/migrations/0017_work_items.sql': '3b4ddb2af29ec68632606a7f110e2e5ef7b026d35bf28f492e7cce95df948ee2',
  'db/migrations/0018_worker_runtime.sql': '257ccccb8f928d18f0db2a7ff0e0babc3d3c3905a164565ef73769ac24327016',
};
for (const [rel, want] of Object.entries(LEGACY_HASHES)) {
  const txt = read(rel);
  if (txt === null) {
    ok('legacy migration exists: ' + rel, false, 'thiếu file');
  } else {
    // Normalize line endings so both LF (Linux CI) and CRLF (Windows autocrlf)
    // checkouts match the pinned legacy migration hashes without false alarms.
    const rawHash = sha256(readFileSync(join(REPO, rel)));
    const lfHash = sha256(Buffer.from(txt.replace(/\r\n/g, '\n'), 'utf8'));
    const crlfHash = sha256(Buffer.from(txt.replace(/\r?\n/g, '\r\n'), 'utf8'));
    ok('legacy migration unchanged: ' + rel, rawHash === want || lfHash === want || crlfHash === want, 'sha256=' + rawHash);
  }
}

const MIGRATION_SPECS = [
  {
    file: 'db/migrations/0019_scorers_benchmarks.sql',
    tables: ['scorer_results', 'benchmark_suites', 'benchmark_tasks', 'benchmark_runs', 'benchmark_trials'],
    patterns: [
      ['scorer_results_result_shape', /scorer_results_result_shape[\s\S]*?status\s*=\s*'succeeded'[\s\S]*?classification\s+IS\s+NOT\s+NULL[\s\S]*?score\s+IS\s+NOT\s+NULL[\s\S]*?passed\s+IS\s+NOT\s+NULL[\s\S]*?status\s*<>\s*'succeeded'[\s\S]*?classification\s+IS\s+NULL[\s\S]*?score\s+IS\s+NULL[\s\S]*?passed\s+IS\s+NULL/i],
      ['scorer_results_dedupe_uq', /scorer_results_dedupe_uq/i],
      ['scorer_results_current_uq partial WHERE is_current', /scorer_results_current_uq[\s\S]*?WHERE\s+is_current/i],
      ['trigger enum auto|manual|benchmark', /trigger[\s\S]*?IN\s*\(\s*'auto'\s*,\s*'manual'\s*,\s*'benchmark'\s*\)/i],
      ['budget_task_id column', /\bbudget_task_id\b/i],
      ['benchmark_runs_idem_uq', /benchmark_runs_idem_uq/i],
      ['benchmark_trials unique (run, task, config, repetition)', /UNIQUE\s*\(\s*benchmark_run_id\s*,\s*task_id\s*,\s*configuration_name\s*,\s*repetition\s*\)/i],
    ],
  },
  {
    file: 'db/migrations/0020_automation_triggers.sql',
    tables: ['integration_deliveries', 'integration_replies'],
    patterns: [
      ['ALTER automations add columns', /ALTER\s+TABLE\s+automations[\s\S]*?ADD\s+COLUMN\s+IF\s+NOT\s+EXISTS\s+factory_id/i],
      ['automations.trigger_spec', /ADD\s+COLUMN\s+IF\s+NOT\s+EXISTS\s+trigger_spec/i],
      ['automations.target_worker/target_stage/target_overrides', /ADD\s+COLUMN\s+IF\s+NOT\s+EXISTS\s+target_worker[\s\S]*?ADD\s+COLUMN\s+IF\s+NOT\s+EXISTS\s+target_stage/i],
      ['trigger_kind check includes cron,event,webhook', /CHECK\s*\(\s*trigger_kind\s+IN\s*\([^)]*'cron'[^)]*'event'[^)]*'webhook'[^)]*\)\s*\)/i],
      ['integration_deliveries UNIQUE(source, delivery_id)', /UNIQUE\s*\(\s*source\s*,\s*delivery_id\s*\)/i],
      ['integration_replies UNIQUE(dedupe_key)', /UNIQUE\s*\(\s*dedupe_key\s*\)/i],
      ['automations_factory_name_trigger_uidx', /automations_factory_name_trigger_uidx/i],
    ],
  },
  {
    file: 'db/migrations/0021_self_improvement.sql',
    tables: ['improvement_proposals', 'improvement_failures', 'artifacts', 'factory_pull_requests', 'factory_pr_events', 'metrics_snapshots'],
    patterns: [
      ['view v_factory_task_spend', /CREATE\s+OR\s+REPLACE\s+VIEW\s+v_factory_task_spend/i],
      ['inference_tenths = spent_cents - runtime_charge_cents', /spent_cents\s*-\s*.*runtime_charge_cents[\s\S]*?AS\s+inference_tenths/i],
      ['improvement_proposals_active_uq partial unique', /improvement_proposals_active_uq[\s\S]*?WHERE\s+status\s+IN\s*\([^)]*'queued'[^)]*'running'[^)]*'evaluating'[^)]*'proposed'[^)]*'pr_opened'[^)]*\)/i],
      ['artifacts_locator check', /artifacts_locator[\s\S]*?pr_link[\s\S]*?preview_url/i],
      ['factory_pull_requests UNIQUE(repo, number)', /UNIQUE\s*\(\s*repo\s*,\s*number\s*\)/i],
      ['D9 benchmark_run_id/eval_summary', /benchmark_run_id[\s\S]*?eval_summary/i],
      ['R27 regression_section column', /\bregression_section\b/i],
      ['D10 harness_components column', /\bharness_components\b/i],
      ['decision_evidence_id column', /\bdecision_evidence_id\b/i],
    ],
  },
];

for (const spec of MIGRATION_SPECS) {
  const raw = read(spec.file);
  if (raw === null) {
    ok(spec.file + ' exists', false, 'chưa triển khai');
    continue;
  }
  ok(spec.file + ' exists', true);
  const sql = stripSqlComments(raw);
  ok(spec.file + ': up-only 1 transaction (BEGIN/COMMIT)', countMatches(sql, /\bBEGIN\b/gi) === 1 && countMatches(sql, /\bCOMMIT\b/gi) === 1 && !/\bROLLBACK\b/i.test(sql),
    'BEGIN=' + countMatches(sql, /\bBEGIN\b/gi) + ' COMMIT=' + countMatches(sql, /\bCOMMIT\b/gi) + ' ROLLBACK=' + /\bROLLBACK\b/i.test(sql));
  ok(spec.file + ': no destructive DROP TABLE', !/\bDROP\s+TABLE\b/i.test(sql));
  const tables = tablesIn(sql);
  for (const t of spec.tables) {
    ok(spec.file + ': table ' + t, tables.has(t));
  }
  for (const [name, re] of spec.patterns) {
    ok(spec.file + ': ' + name, re.test(sql));
  }
}

// ---------------------------------------------------------------------------
section('G0.2 — Load-bearing rules R23–R32 artifacts');
// ---------------------------------------------------------------------------
const rulesText = read('docs/architecture/load-bearing-rules.md');
ok('docs/architecture/load-bearing-rules.md exists', rulesText !== null);
if (rulesText) {
  const rows = rulesText.split(/\r?\n/).filter((l) => l.trim().startsWith('|'));
  const rules = new Map();
  for (const row of rows) {
    const p = row.split('|').map((s) => s.trim());
    if (p.length >= 5 && /^R[0-9]+$/.test(p[1])) {
      rules.set(p[1], { rule: p[2], enforced: p[4] });
    }
  }
  const requiredRules = ['R23', 'R24', 'R25', 'R26', 'R27', 'R28', 'R29', 'R31', 'R32'];
  for (const id of requiredRules) {
    const r = rules.get(id);
    ok('rule ' + id + ' declared', !!r, 'thiếu dòng luật');
    if (!r) continue;
    const artifacts = r.enforced.split(',').map((s) => s.trim()).filter(Boolean);
    ok('rule ' + id + ' has Enforced by path', artifacts.length > 0);
    for (const a of artifacts) {
      const txt = read(a);
      if (txt === null) {
        ok('rule ' + id + ' artifact exists: ' + a, false, 'chưa có file test');
      } else {
        const hasTest = a.endsWith('.go') ? /func\s+Test[A-Za-z0-9_]*\s*\(/.test(txt) : (a.endsWith('.mjs') ? /\btest\s*\(/.test(txt) : true);
        ok('rule ' + id + ' artifact has a real test: ' + a, hasTest, 'file không chứa func Test/test()');
      }
    }
  }
  // Every rule row at all must point to existing files (same contract as load_bearing_rules_test.mjs).
  const missingAll = [];
  for (const [id, r] of rules) {
    for (const a of r.enforced.split(',').map((s) => s.trim()).filter(Boolean)) {
      if (!exists(a)) missingAll.push(id + '→' + a);
    }
  }
  ok('all load-bearing rules point to existing artifacts', missingAll.length === 0, missingAll.join(', '));
}

// Advisory spec test-plan files (not referenced by rules table but named in specs).
for (const rel of [
  'tests/integration/f18_routes_test.go',
  'tests/integration/f18_migration_test.go',
  'tests/integration/f19_webhook_github_intake_test.go',
  'tests/integration/f20_routes_auth_test.go',
  'tests/integration/f20_artifacts_test.go',
  'tests/integration/f20_metrics_test.go',
]) {
  if (!exists(rel)) warn('spec test-plan artifact chưa có: ' + rel);
}

// ---------------------------------------------------------------------------
section('G0.3 — x-aegis registry (F15 validator, Bug Fixer lane)');
// ---------------------------------------------------------------------------
const xaegis = read('internal/factory/definition/xaegis.go');
ok('internal/factory/definition/xaegis.go exists', xaegis !== null);
if (xaegis) {
  function block(name) {
    const m = xaegis.match(new RegExp('\\b' + name + '\\s*=\\s*map\\[string\\]bool\\s*\\{([\\s\\S]*?)\\n\\s*\\}'));
    return m ? m[1] : '';
  }
  const registry = [
    ['allowedFactoryXAegisKeys', ['judgeDefaults', 'evaluation', 'metrics', 'selfImprovement', 'scorerBudget']],
    // `rules` is validated inside x-aegis.evaluator {mode, rules[]} in the F15/F18 contract.
    ['allowedScorerXAegisKeys', ['judge', 'selfImprovement', 'evaluator']],
    ['allowedSelfImpKeys', ['mode', 'failedRunThreshold', 'reviewerType', 'reviewerEmails', 'budgetUSD', 'regressionGate']],
    ['allowedEvaluationKeys', ['scorerBudgetUsd', 'benchmarkBudgetUsd', 'maxParallel', 'practiceClone']],
    ['allowedRegressionGateKeys', ['enabled', 'suiteSlug', 'maxCandidates', 'minScoreDelta', 'maxRegressions', 'evalBudgetUSD']],
    ['allowedMetricsKeys', ['platformHourlyRateUSD', 'agentLogins']],
    ['allowedPracticeCloneKeys', ['enabled', 'templateDb']],
    ['allowedJudgeDefaultsKeys', ['provider', 'model', 'route']],
  ];
  for (const [name, keys] of registry) {
    const body = block(name);
    ok('registry block ' + name + ' found', body.length > 0);
    for (const k of keys) {
      ok(name + ' allows key "' + k + '"', new RegExp('"' + k + '"\\s*:\\s*true').test(body));
    }
  }
  ok('selfImprovement key allowed at factory level', /"selfImprovement"\s*:\s*true/.test(block('allowedFactoryXAegisKeys')));
  // Chốt 2026-12-23: canonical x-aegis.evaluator = object {mode, rules[]};
  // verify spec F18 §4.1 matches the F15/F18 implementation.
  const evalValidate = read('internal/factory/eval/validate.go') || '';
  const f18Spec = read('docs/superpowers/specs/2026-12-21-aegis-f18-scorers-benchmarks-design.md') || '';
  const codeObject = /must be an object/.test(evalValidate) && /evaluator\.rules/.test(evalValidate);
  const specObject = /x-aegis\.evaluator`\s*\|\s*object\s*`\{mode/.test(f18Spec);
  ok('evaluator shape: code và spec F18 §4.1 cùng dùng object {mode, rules[]}', codeObject && specObject);
}

// ---------------------------------------------------------------------------
section('G0.4 — Source guardrails (R27, R32, D19.9/D19.10, B6/B7/B8)');
// ---------------------------------------------------------------------------
function nonTestGoIn(relDir) {
  return listFiles(relDir, (p) => p.endsWith('.go') && !p.endsWith('_test.go'));
}
function relPath(p) {
  return relative(REPO, p).replace(/\\/g, '/');
}
function stripGoLineComments(line) {
  const i = line.indexOf('//');
  return i >= 0 ? line.slice(0, i) : line;
}
function searchLiterals(files, needles) {
  const found = new Map();
  for (const f of files) {
    const txt = readFileSync(f, 'utf8');
    txt.split(/\r?\n/).forEach((line, idx) => {
      const code = stripGoLineComments(line);
      for (const needle of needles) {
        if (code.includes(needle) && !found.has(needle)) {
          found.set(needle, relPath(f) + ':' + (idx + 1));
        }
      }
    });
  }
  return found;
}

// R27: selfimprove package must exist and never call apply/sync/merge APIs.
const selfimpFiles = nonTestGoIn('internal/factory/selfimprove');
ok('internal/factory/selfimprove has Go source', selfimpFiles.length > 0, 'chưa triển khai');
if (selfimpFiles.length > 0) {
  const forbidden = ['MergePullRequest', 'mergePullRequest', 'definitions/apply', 'definitions/sync', 'ApplyDefinition', 'SyncDefinition', 'DefinitionApply', 'DefinitionSync'];
  const hits = [];
  for (const needle of forbidden) {
    for (const f of selfimpFiles) {
      const txt = readFileSync(f, 'utf8');
      txt.split(/\r?\n/).forEach((line, idx) => {
        const code = stripGoLineComments(line);
        if (!code.includes(needle)) return;
        // Prompt text / comments that explicitly forbid the call are not a call site.
        if (/do NOT|DO NOT|KHÔNG|không được|cấm|never|forbid|prohibit/i.test(code)) return;
        hits.push(needle + '@' + relPath(f) + ':' + (idx + 1));
      });
    }
  }
  ok('R27: selfimprove không gọi merge/apply/sync', hits.length === 0, hits.join(', '));
}

// F18 eval package: B2/B6/B7/B8 literals.
const evalFiles = nonTestGoIn('internal/factory/eval');
ok('internal/factory/eval has Go source', evalFiles.length > 0, 'chưa triển khai');
if (evalFiles.length > 0) {
  const needB6 = ['regex_match', 'json_schema', 'exit_code', 'required_artifact'];
  const gotB6 = searchLiterals(evalFiles, needB6);
  for (const n of needB6) ok('B6 deterministic rule type literal present: ' + n, gotB6.has(n));
  const evalNeed = ['__correctness__', 'regressions'];
  const gotEval = searchLiterals(evalFiles, evalNeed);
  for (const n of evalNeed) ok('F18 literal present in eval: ' + n, gotEval.has(n));
  // B7/B8 symbols may live in eval, router or node-daemon; search them where they are actually implemented.
  const internalAll = nonTestGoIn('internal').concat(nonTestGoIn('cmd'));
  const daemonJs = listFiles('node-daemon', (p) => p.endsWith('.mjs') && !p.includes('_test'));
  const allB78 = [
    ...internalAll.map((f) => ({ f, txt: readFileSync(f, 'utf8') })),
    ...daemonJs.map((f) => ({ f, txt: readFileSync(f, 'utf8') })),
  ];
  for (const n of ['AEGIS_PRACTICE_DB_URL', 'candidate_definition_snapshot_id', 'tasks/promote']) {
    // bench.go currently emits lowercase context/manifest key `aegis_practice_db_url` + PracticeDBURL field;
    // the spec (F18 §5.1.4) requires trial env `AEGIS_PRACTICE_DB_URL`. The daemon/container bridge has to map one to the other.
    const alt = n === 'AEGIS_PRACTICE_DB_URL' ? allB78.find(({ txt }) => /aegis_practice_db_url|PracticeDBURL/.test(txt)) : null;
    const hit = allB78.find(({ txt }) => txt.includes(n));
    ok('B7/B8 literal present (internal/ hoặc node-daemon): ' + n, !!hit,
      hit ? '' : (alt ? 'chưa thấy env AEGIS_PRACTICE_DB_URL; chỉ thấy key nội bộ aegis_practice_db_url/PracticeDBURL — cần bridge sang env trial' : 'chưa thấy'));
  }
}

// F19 R32/D19.9/D19.10 literals across integration + automation + router (non-test).
const f19Scope = [
  ...nonTestGoIn('internal/factory/integration'),
  ...nonTestGoIn('internal/automation'),
  ...nonTestGoIn('internal/router'),
];
ok('internal/factory/integration has Go source', nonTestGoIn('internal/factory/integration').length > 0, 'chưa triển khai');
for (const n of ['X-AEGIS-Work-Item', 'X-AEGIS-Authority-Chain-Hash', 'application_name', 'aegis.authority_chain', 'statement_timeout', 'AEGIS_INTEGRATION_MAX_CONCURRENT_FANOUT']) {
  const got = searchLiterals(f19Scope, [n]);
  ok('D19.9/D19.10/R32 literal present: ' + n, got.has(n), got.has(n) ? got.get(n) : 'chưa thấy trong integration/automation/router');
}
const redactCallers = f19Scope.filter((f) => {
  const t = readFileSync(f, 'utf8');
  return t.includes('aegis/internal/redact') && /Reply|X-AEGIS-|integration|webhook/i.test(t);
});
ok('R32: có ít nhất 1 file outbound F19 import internal/redact', redactCallers.length > 0,
  redactCallers.length ? relPath(redactCallers[0]) : 'chưa thấy import internal/redact trong integration/automation/router');

// Advisory R28: metrics package should read money from task_budget only.
const metricsFiles = nonTestGoIn('internal/factory/metrics');
if (metricsFiles.length === 0) {
  warn('internal/factory/metrics chưa có source (đang chờ lane F20)');
} else {
  const suspicious = [];
  for (const f of metricsFiles) {
    const txt = readFileSync(f, 'utf8');
    txt.split(/\r?\n/).forEach((line, idx) => {
      const code = stripGoLineComments(line);
      if (/cost_tenths|run_cost_tenths|judge_cost_tenths/.test(code)) {
        suspicious.push(relPath(f) + ':' + (idx + 1));
      }
    });
  }
  const computeSource = (read('internal/factory/metrics/compute.go') || '').replace(/\/\/.*$/gm, '');
  const computeUsesCost = /\bCostTenths\b/.test(computeSource);
  const readOnlyInSource = suspicious.every((s) => s.startsWith('internal/factory/metrics/postgres_source.go:'));
  if (suspicious.length && (!readOnlyInSource || computeUsesCost)) {
    warn('R28: metrics package có tham chiếu cost_tenths của scorer/benchmark — QA review thủ công để chắc không cộng trùng', suspicious.slice(0, 6).join(', '));
  } else {
    ok('R28: money chỉ từ task_budget; cost_tenths chỉ đọc vào DTO ở postgres_source, không vào compute', true);
  }
}

// F20 self-improve B/D9/D10 literals.
if (selfimpFiles.length > 0) {
  const got = searchLiterals(selfimpFiles, [
    'regression_gate_failed', 'regressionGate', 'harness_components', 'Regressions addressed',
    'factory.improvement', 'regression_gate_pass_rate',
  ]);
  for (const n of ['regression_gate_failed', 'regressionGate', 'harness_components', 'Regressions addressed', 'factory.improvement']) {
    ok('F20 literal present in selfimprove: ' + n, got.has(n), got.has(n) ? got.get(n) : '');
  }
  const harnessOK = searchLiterals(selfimpFiles, ['prompt', 'skill', 'router', 'tool_config', 'app_code']);
  ok('D10 harness components literals present', ['prompt', 'skill', 'router', 'tool_config', 'app_code'].every((k) => harnessOK.has(k)));
}

// ---------------------------------------------------------------------------
section('G0.5 — Routes, MCP, console, daemon presence (AC check)');
// ---------------------------------------------------------------------------
const routerFiles = nonTestGoIn('internal/router');
const routerText = routerFiles.map((f) => readFileSync(f, 'utf8')).join('\n');
const routeChecks = [
  ['F18 route scorers', /\/scorers/],
  ['F18 route benchmarks', /\/benchmarks/],
  ['F18 route benchmark run cancel', /\/cancel/],
  ['F18 route tasks/promote (B7)', /tasks\/promote/],
  ['F19 webhook source route', /\/webhooks\//],
  ['F19 route integrations', /\/integrations/],
  ['F19 route deliveries', /\/deliveries/],
  ['F19 route automations fire', /\/fire/],
  ['F20 route metrics', /\/metrics/],
  ['F20 route improvements', /\/improvements/],
  ['F20 route artifacts', /\/artifacts/],
  ['F20 route artifact content', /\/content/],
  ['F20 route artifact revoke', /\/revoke/],
];
for (const [name, re] of routeChecks) ok(name + ' registered in internal/router', re.test(routerText));

ok('F20 MCP tool aegis_factory_metrics registered', /aegis_factory_metrics/.test(routerText));
ok('F20 MCP tool aegis_improvement_list registered', /aegis_improvement_list/.test(routerText));
ok('F18 adds no MCP tool (no aegis_scorer/benchmark/eval tool)', !/aegis_(scorer|benchmark|eval)/i.test(routerText));

for (const rel of [
  'admin-console/src/screens/FactoryMetrics.tsx',
  'admin-console/src/screens/FactoryImprovements.tsx',
  'admin-console/tests/unit/FactoryMetrics.test.tsx',
  'admin-console/tests/unit/FactoryImprovements.test.tsx',
]) {
  ok('console artifact exists: ' + rel, exists(rel));
}
const appTsx = read('admin-console/src/App.tsx') || '';
ok('console routes registered in App.tsx', /FactoryMetrics/.test(appTsx) && /FactoryImprovements/.test(appTsx));
ok('node-daemon self_improve executor exists', exists('node-daemon/executors/self_improve.mjs'));
const daemonSrc = read('node-daemon/daemon.mjs') || '';
ok('node-daemon routes Context.kind=self_improvement', /self_improvement/.test(daemonSrc));

// ---------------------------------------------------------------------------
section('G0.6 — Production wiring (lead-owned integration; source call sites, non-test)');
// ---------------------------------------------------------------------------
const cmdGo = listFiles('cmd', (p) => p.endsWith('.go') && !p.endsWith('_test.go'));
const routerGo = nonTestGoIn('internal/router');
const wiringFiles = [...cmdGo, ...routerGo];
const wiringText = wiringFiles.map((f) => readFileSync(f, 'utf8')).join('\n');
function wired(fnName) {
  // A function is wired when it is *called* from a non-test file other than its own definition line.
  const re = new RegExp('\\b' + fnName + '\\s*\\(', 'g');
  for (const f of wiringFiles) {
    const txt = readFileSync(f, 'utf8');
    const lines = txt.split(/\r?\n/);
    for (let idx = 0; idx < lines.length; idx++) {
      const code = stripGoLineComments(lines[idx]);
      if (!re.test(code)) { re.lastIndex = 0; continue; }
      re.lastIndex = 0;
      if (/^func\s+/.test(code.trim())) continue;
      if (code.includes('func '+fnName)) continue;
      if (relPath(f).endsWith('internal/router/' + fnName + '.go')) continue;
      return relPath(f) + ':' + (idx + 1);
    }
  }
  return null;
}
const wiringChecks = [
  ['F18 eval routes wired', 'RegisterEvalRoutes'],
  ['F19 integration/automation routes wired', 'RegisterFactoryIntegrationRoutes'],
  ['F19 webhook routes wired', 'RegisterFactoryWebhookRoutes'],
  ['F20 metrics/improvement/artifact routes wired', 'RegisterF20Routes'],
  ['F20 MCP tools wired', 'RegisterF20MCPTools'],
];
for (const [label, fn] of wiringChecks) {
  const at = wired(fn);
  ok(label + ' (' + fn + ' called outside definition/tests)', !!at, at ? '' : 'chưa thấy call site trong cmd/ hoặc internal/router/ (lead giữ wiring) — routes chưa chạy thật trên gateway');
}

// ---------------------------------------------------------------------------
section('Summary');
// ---------------------------------------------------------------------------
console.log('PASS=' + nPass + ' FAIL=' + failures.length + ' WARN=' + nWarn);
if (warnings.length) {
  console.log('\nWarnings:');
  for (const w of warnings) console.log('  - ' + w);
}
if (failures.length) {
  console.log('\nFailures:');
  for (const f of failures) console.log('  - ' + f);
}
process.exit(failures.length > 0 ? 1 : 0);
