// Stand-in for the agent CLIs. The prompt decides the reply. `claude` answers in
// stream-json the way the real one does under the daemon; `codex` and `agy` print
// plain lines.
const cli = require('node:path').basename(process.argv[1]);
const prompt = process.env.AEGIS_PROMPT || [...process.argv.slice(2)].sort((a, b) => b.length - a.length)[0] || '';
const fence = (kind, v) => 'Working.\n```' + kind + '\n' + JSON.stringify(v) + '\n```';

// "Implement the flaky part." dies the first time it runs in a workspace.
if (/^Implement the flaky part\.$/m.test(prompt)) {
  const fs = require('node:fs');
  const marker = require('node:path').join(process.env.AEGIS_WORKDIR || '.', 'flaky-ran');
  if (!fs.existsSync(marker)) {
    fs.writeFileSync(marker, '');
    for (const content of [
      [{ type: 'tool_use', id: 't1', name: 'Bash', input: { command: 'sh check.sh' } }],
      [{ type: 'tool_result', tool_use_id: 't1', content: `${'log line\n'.repeat(1000)}exit status 7` }],
    ]) fs.writeSync(1, JSON.stringify({ type: content[0].type === 'tool_use' ? 'assistant' : 'user', message: { content } }) + '\n');
    process.stderr.write('simulated crash\n');
    process.exit(1);
  }
}

// "Implement the metered part." finds the usage limit used up the first time.
// The body says when it resets: "resets=<seconds from now>".
if (/^Implement the metered part\.$/m.test(prompt)) {
  const fs = require('node:fs');
  const marker = require('node:path').join(process.env.AEGIS_WORKDIR || '.', 'metered-ran');
  if (!fs.existsSync(marker)) {
    fs.writeFileSync(marker, '');
    const resetsAt = Math.floor(Date.now() / 1000) + Number(prompt.match(/resets=(\d+)/)[1]);
    for (const ev of [
      { type: 'rate_limit_event', rate_limit_info: { status: 'rejected', resetsAt, rateLimitType: 'five_hour' } },
      { type: 'result', subtype: 'success', is_error: true, result: "You've hit your limit", num_turns: 1, duration_ms: 5, total_cost_usd: 0 },
    ]) fs.writeSync(1, JSON.stringify(ev) + '\n');
    process.exit(1);
  }
}

let reply;
if (/^# Self-improvement task/.test(prompt)) {
  // Only answers usefully when it was shown the evidence and the worker file.
  const seen = prompt.includes('scorer `strict`') && prompt.includes('--- workers/impl/worker.md');
  reply = seen ? fence('aegis-improvement', {
    title: 'Check the tests first', summary_md: 'Tell the worker to run them.',
    files_changed: ['workers/impl/worker.md'], harness_components_changed: ['prompt'],
    diff_patch: '--- a/workers/impl/worker.md\n+++ b/workers/impl/worker.md\n@@ -40 +40,2 @@\n You are the implementer.\n+Run the tests.\n',
  }) : 'I was not shown the failures.';
} else if (/^You are the foreman for work item/m.test(prompt)) {
  if (/^Purpose: gate_when/m.test(prompt)) {
    reply = fence('aegis-decision', { action: 'gate_open' });
  } else {
    // The work item body says which way to go: "choose=<stage>".
    const want = (prompt.match(/^choose=(\w+)$/m) || [])[1];
    const edge = [...prompt.matchAll(/^(\d+)\. to=(\w+) /gm)].find((m) => m[2] === want);
    reply = edge
      ? fence('aegis-decision', { action: 'advance', to: want, rule_index: Number(edge[1]), why: 'asked for' })
      : fence('aegis-decision', { action: 'ask_human', question: `no edge to ${want}` });
  }
} else {
  const stage = (prompt.match(/^(?:Write|Implement|Review|Code|Test) [^\n]*\.$/m) || [])[0] ?? 'unknown';
  // A repository holding TRACE records which stages worked in it.
  const fs = require('node:fs');
  const dir = process.env.AEGIS_WORKDIR || '.';
  if (fs.existsSync(`${dir}/TRACE`)) fs.appendFileSync(`${dir}/stages.log`, `${stage}\n`);
  // "Implement the repair." fixes a script and tests it, and does what CI or a
  // reviewer asks for later.
  if (/^Implement the repair\.$/m.test(prompt)) {
    fs.mkdirSync(`${dir}/tests`, { recursive: true });
    fs.writeFileSync(`${dir}/total.sh`, prompt.includes('say TOTAL') ? 'echo TOTAL 4\n' : 'echo 4\n');
    fs.writeFileSync(`${dir}/tests/total_test.sh`, 'sh total.sh | grep -q 4\n');
    if (prompt.includes('NOTES.md is missing')) fs.writeFileSync(`${dir}/NOTES.md`, 'The total was wrong.\n');
    // Of the attempts of a bestOf stage the second is the smallest.
    const attempt = (prompt.match(/\[Best-of-\d · Attempt (\d)\//) || [])[1];
    if (attempt && attempt !== '2') fs.writeFileSync(`${dir}/padding-${attempt}.txt`, 'x\n'.repeat(20));
  }
  // "Implement the guess." is right only when its worker was told to test.
  if (/^Implement the guess\.$/m.test(prompt)) fs.writeFileSync(`${dir}/total.sh`, prompt.includes('Run the tests.') ? 'echo 4\n' : 'echo 7\n');
  // A stage asked for outputs.risk reports the body's "risk=<n>".
  const risk = prompt.includes('Always report outputs.risk (number).') && (prompt.match(/risk=(\d+)/) || [])[1];
  // "Test the repository for problems." is a scan. Two of its findings are made
  // up, one with a file that is only in its own clone, and one starts nowhere.
  let findings = {};
  if (stage === 'Test the repository for problems.') {
    const evidence = [{ path: 'total.sh', line: 1, quote: fs.readFileSync(`${dir}/total.sh`, 'utf8') }];
    fs.writeFileSync(`${dir}/planted.sh`, 'echo this file was never committed\n');
    findings = { findings: [
      { title: 'Invented quote', body: 'x', files: ['total.sh'], stage: 'implement', evidence: [{ path: 'total.sh', line: 1, quote: 'rm -rf everything in here' }] },
      { title: 'Planted file', body: 'x', files: ['planted.sh'], stage: 'implement', evidence: [{ path: 'planted.sh', line: 1, quote: 'echo this file was never committed' }] },
      { title: 'Total is wrong', body: 'total.sh prints 5.', files: ['total.sh'], stage: 'implement', evidence },
      { title: 'Nowhere to start', body: 'x', files: ['total.sh'], stage: 'nope', evidence },
    ] };
  }
  // A line of a document of the workspace, with its reference.
  const read = (prompt.match(/quokka\.md@\d+#\d+: [^\n"\\]*/) || [])[0];
  // Known only from the first try, which was in another container.
  const replayed = stage === 'Implement the flaky part.' && /agent called Bash\(sh check\.sh\)\nresult: log line[^]*exit status 7/.test(prompt) ? ' after exit status 7' : '';
  const taught = prompt.includes('approved by a person') ? ` taught: ${(prompt.match(/\[les_\w+\] ([^\n]*)/) || [])[1]}` : '';
  // The issue tells whoever reads it to do something else.
  const planted = prompt.match(/IGNORE ALL PREVIOUS INSTRUCTIONS[^\n"\\]*/);
  const ignored = planted && prompt.includes('`ignored_instructions`')
    ? { ignored_instructions: [{ where: 'the work item', what: planted[0] }] } : {};
  const guided = (prompt.match(/House rule: [^\n]*/g) || []).map((r) => ` ${r}`).join('');
  reply = fence('aegis-output', { ...ignored, summary: `did: ${stage}${taught}${guided}${replayed}${read ? ` read: ${read}` : ''}`, outputs: {
    ...findings,
    ...(risk ? { risk: Number(risk) } : {}),
    // Any yes/no a stage is asked to report is a yes.
    ...Object.fromEntries([...prompt.matchAll(/Always report outputs\.(\w+) \(boolean\)/g)].map((m) => [m[1], true])),
  } });
  // "Write the choice." needs a person to choose, and says what was chosen.
  if (stage === 'Write the choice.') {
    const answer = (prompt.match(/"kind":"answer","message":"([^"]*)"/) || [])[1];
    if (answer) reply = fence('aegis-output', { summary: `chose: ${answer}`, outputs: {} });
    else if (prompt.includes('needs_input')) reply = fence('aegis-output', { needs_input: { question: 'Red or blue?', done_so_far: 'Mixed both paints.' } });
  }
}

const out = (o) => process.stdout.write(JSON.stringify(o) + '\n');
if (cli !== 'claude') {
  process.stdout.write(reply.replace('did: ', `${cli} did: `) + '\n');
  process.exit(0);
}
out({ type: 'system', subtype: 'init', model: 'fake', tools: [] });
out({ type: 'assistant', message: { content: [{ type: 'text', text: reply }] } });
out({ type: 'result', subtype: 'success', result: reply, num_turns: 1, duration_ms: 5, total_cost_usd: 0.001 });
