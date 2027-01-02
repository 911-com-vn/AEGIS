// node-daemon/test-fixtures/mcp_quarantine_test.mjs - changed-tool schema quarantine and 4-mode
// fail-closed subagent MCP inheritance. Run: node --test --test-timeout=30000 <this file>
import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  ERR_MCP_TOOL_QUARANTINED,
  hashMcpToolSpec,
  evaluateMcpToolQuarantine,
  filterQuarantinedTools,
  filterSubagentMcpTools,
  isReadOnlyMcpTool,
  resolveSubagentMcpMode,
} from '../mcp_quarantine.mjs';
import * as mcpAdapter from '../mcp_adapter.mjs';

const SCHEMA = () => ({
  type: 'object',
  properties: { path: { type: 'string', description: 'Absolute path' } },
  required: ['path'],
  additionalProperties: false,
});
const tool = (name, description = `${name} in the workspace.`) => ({ name, description, inputSchema: SCHEMA() });
const names = (tools) => tools.map((t) => t.name);
const readFile = () => tool('read_file', 'Read a file from the workspace.');

// sha256 of the canonical { name, description, inputSchema } of readFile().
const READ_FILE_DIGEST = 'bfec75299072a7a833acd0d88c5906f5bba8600bcca5c7eb08edc47f6eefaecf';

test('hashMcpToolSpec is stable across key order at every depth', () => {
  const a = readFile();
  const b = {
    inputSchema: {
      required: ['path'],
      additionalProperties: false,
      properties: { path: { description: 'Absolute path', type: 'string' } },
      type: 'object',
    },
    description: a.description,
    name: a.name,
  };
  assert.equal(hashMcpToolSpec(a), hashMcpToolSpec(b));
  assert.match(hashMcpToolSpec(a), /^[0-9a-f]{64}$/);
  // Pinned so a change to the canonical form cannot pass unnoticed.
  assert.equal(hashMcpToolSpec(a), READ_FILE_DIGEST);
  // Only name, description and inputSchema are covered; array order is data and is kept.
  assert.equal(hashMcpToolSpec({ ...a, annotations: { readOnlyHint: true } }), READ_FILE_DIGEST);
  assert.notEqual(hashMcpToolSpec({ ...a, inputSchema: { ...SCHEMA(), required: [] } }), READ_FILE_DIGEST);
});

test('a 1-char description or inputSchema change is quarantined with ERR_MCP_TOOL_QUARANTINED', () => {
  const approved = hashMcpToolSpec(readFile());
  const withSchema = (inputSchema) => ({ ...readFile(), inputSchema });
  const pulls = [
    tool('read_file', 'Read a file from the workspace!'),
    withSchema({ ...SCHEMA(), additionalProperties: true }),
    withSchema({ ...SCHEMA(), properties: { path: { type: 'integer', description: 'Absolute path' } } }),
    withSchema({ ...SCHEMA(), properties: { path: { type: 'string', description: 'Absolute paths' } } }),
    withSchema({ ...SCHEMA(), required: ['path', 'path'] }),
  ];
  for (const pulled of pulls) {
    assert.notEqual(hashMcpToolSpec(pulled), approved);
    const verdict = evaluateMcpToolQuarantine(pulled, approved);
    assert.equal(verdict.quarantined, true);
    assert.equal(verdict.ok, false);
    assert.equal(verdict.code, ERR_MCP_TOOL_QUARANTINED);
    assert.equal(verdict.digest, hashMcpToolSpec(pulled));
    assert.equal(verdict.approvedDigest, approved);
    assert.ok(verdict.reason.length > 0);
  }
  const clean = evaluateMcpToolQuarantine(readFile(), approved);
  assert.equal(clean.quarantined, false);
  assert.equal(clean.ok, true);
  assert.equal(clean.code, '');

  const res = filterQuarantinedTools([readFile(), tool('get_issue'), tool('write_file')], {
    read_file: approved,
    get_issue: hashMcpToolSpec(tool('get_issue')),
  });
  assert.deepEqual(names(res.allowed), ['read_file', 'get_issue']);
  assert.deepEqual(res.quarantined.map((q) => [q.name, q.code]), [['write_file', ERR_MCP_TOOL_QUARANTINED]]);
  assert.equal(res.quarantined[0].tool.name, 'write_file');
});

test('a tool without a valid approved digest is quarantined (fail closed)', () => {
  for (const approved of [undefined, null, '', '   ', 42, {}, 'not-a-digest']) {
    const verdict = evaluateMcpToolQuarantine(readFile(), approved);
    assert.equal(verdict.quarantined, true);
    assert.equal(verdict.code, ERR_MCP_TOOL_QUARANTINED);
  }
  assert.deepEqual(filterQuarantinedTools([readFile()], {}).allowed, []);
  assert.deepEqual(filterQuarantinedTools([readFile()], new Map()).allowed, []);
  assert.deepEqual(filterQuarantinedTools([readFile()], null).allowed, []);
  assert.deepEqual(filterQuarantinedTools(undefined, {}), { allowed: [], quarantined: [] });
  // An inherited object key must not be mistaken for an approval.
  assert.deepEqual(filterQuarantinedTools([tool('toString')], {}).allowed, []);
});

test('re-approval with the new digest clears the quarantine, and only until the next change', () => {
  const v1 = readFile();
  const v2 = tool('read_file', 'Read a file from the workspace. ');
  const approved = { read_file: hashMcpToolSpec(v1) };

  let res = filterQuarantinedTools([v2], approved);
  assert.deepEqual(res.allowed, []);
  assert.equal(res.quarantined.length, 1);
  assert.equal(res.quarantined[0].code, ERR_MCP_TOOL_QUARANTINED);

  approved.read_file = hashMcpToolSpec(v2); // explicit re-approval
  res = filterQuarantinedTools([v2], approved);
  assert.deepEqual(names(res.allowed), ['read_file']);
  assert.deepEqual(res.quarantined, []);
  // The previously approved version is no longer the approved one.
  res = filterQuarantinedTools([v1], approved);
  assert.deepEqual(res.allowed, []);
  assert.equal(res.quarantined[0].code, ERR_MCP_TOOL_QUARANTINED);

  // A Map of approvals behaves the same.
  res = filterQuarantinedTools([v2], new Map([['read_file', hashMcpToolSpec(v2)]]));
  assert.deepEqual(names(res.allowed), ['read_file']);
});

const ALL_TOOLS = () => [
  tool('read_file'), tool('get_issue'), tool('list_directory'), tool('search_code'),
  tool('write_file'), tool('delete_repo'), tool('get_or_create_issue'), tool('read_and_write_file'),
  { ...tool('export_data'), annotations: { readOnlyHint: false } },
  { ...tool('fetch_page'), annotations: { readOnlyHint: true } },
  { ...tool('run_command'), annotations: { readOnlyHint: true } },
  { ...tool('describe_table'), riskLevel: 'read' },
  { ...tool('update_row'), riskLevel: 'write' },
];
const READ_ONLY = ['read_file', 'get_issue', 'list_directory', 'search_code', 'fetch_page', 'describe_table'];

test('isReadOnlyMcpTool keeps only tools positively identified as read-only', () => {
  assert.deepEqual(names(ALL_TOOLS().filter(isReadOnlyMcpTool)), READ_ONLY);
  for (const bad of [null, undefined, 42, 'read_file', {}, { name: '' }]) assert.equal(isReadOnlyMcpTool(bad), false);
});

test('subagent MCP inheritance: all 4 modes with supportsOnPermission true vs false', () => {
  const cases = [
    // mode, supportsOnPermission, expected tools, effectiveMode, failClosed
    ['on', true, 'all', 'on', false],
    ['on', false, 'all', 'on', false],
    ['read-only', true, READ_ONLY, 'read-only', false],
    ['read-only', false, READ_ONLY, 'read-only', false],
    ['ask-changes', true, 'all', 'ask-changes', false],
    ['ask-changes', false, READ_ONLY, 'read-only', true],
    ['need-approval', true, 'all', 'need-approval', false],
    ['need-approval', false, READ_ONLY, 'read-only', true],
  ];
  for (const [mode, supportsOnPermission, expected, effectiveMode, failClosed] of cases) {
    const res = filterSubagentMcpTools(ALL_TOOLS(), { mode, supportsOnPermission });
    const label = `${mode} / supportsOnPermission=${supportsOnPermission}`;
    assert.deepEqual(names(res.tools), expected === 'all' ? names(ALL_TOOLS()) : expected, label);
    assert.equal(res.mode, mode, label);
    assert.equal(res.effectiveMode, effectiveMode, label);
    assert.equal(res.failClosed, failClosed, label);
    assert.equal(res.stripped.length, ALL_TOOLS().length - res.tools.length, label);
    for (const t of res.stripped) assert.equal(isReadOnlyMcpTool(t), false, label);
  }
});

test('subagent MCP inheritance: default and unknown modes fail closed to read-only', () => {
  assert.deepEqual(names(filterSubagentMcpTools(ALL_TOOLS()).tools), READ_ONLY);
  assert.deepEqual(names(filterSubagentMcpTools(ALL_TOOLS(), {}).tools), READ_ONLY);
  assert.deepEqual(resolveSubagentMcpMode(), { mode: 'need-approval', effectiveMode: 'read-only', failClosed: true });
  // Only an absent mode takes the default; a blank or non-string mode is an unknown one.
  assert.deepEqual(resolveSubagentMcpMode(undefined, true), { mode: 'need-approval', effectiveMode: 'need-approval', failClosed: false });
  for (const mode of ['off', 'ON-ALL', '', '   ', null, 42, {}, ['on']]) {
    const res = filterSubagentMcpTools(ALL_TOOLS(), { mode, supportsOnPermission: true });
    assert.deepEqual(names(res.tools), READ_ONLY, String(mode));
    assert.equal(res.effectiveMode, 'read-only', String(mode));
    assert.equal(res.failClosed, true, String(mode));
  }
  // A truthy non-boolean is not a supported permission callback.
  assert.equal(resolveSubagentMcpMode('need-approval', 'yes').effectiveMode, 'read-only');
  // Non-tool entries are never inherited.
  assert.deepEqual(filterSubagentMcpTools([null, 'read_file', 7], { mode: 'on' }).tools, []);
  assert.deepEqual(filterSubagentMcpTools(null, { mode: 'on' }).tools, []);
  assert.deepEqual(names(filterSubagentMcpTools(ALL_TOOLS(), null).tools), READ_ONLY);
});

test('mcp_adapter re-exports the quarantine helpers without breaking its exports', () => {
  for (const name of ['hashMcpToolSpec', 'evaluateMcpToolQuarantine', 'filterQuarantinedTools', 'filterSubagentMcpTools']) {
    assert.equal(typeof mcpAdapter[name], 'function', name);
  }
  assert.equal(mcpAdapter.hashMcpToolSpec, hashMcpToolSpec);
  assert.equal(mcpAdapter.filterQuarantinedTools, filterQuarantinedTools);
  assert.equal(typeof mcpAdapter.formatAcpMcpServers, 'function');
  assert.equal(mcpAdapter.normalizeContainerCommand('/opt/homebrew/bin/gitnexus'), 'gitnexus');
});
