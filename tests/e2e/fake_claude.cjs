// Stand-in for the Claude CLI: answers in stream-json, the way the real one
// does under the daemon. The prompt decides the reply.
const prompt = process.env.AEGIS_PROMPT || '';
const fence = (kind, v) => 'Working.\n```' + kind + '\n' + JSON.stringify(v) + '\n```';

let reply;
if (/^You are the foreman for work item/m.test(prompt)) {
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
  reply = fence('aegis-output', { summary: `did: ${stage}`, outputs: {} });
}

const out = (o) => process.stdout.write(JSON.stringify(o) + '\n');
out({ type: 'system', subtype: 'init', model: 'fake', tools: [] });
out({ type: 'assistant', message: { content: [{ type: 'text', text: reply }] } });
out({ type: 'result', subtype: 'success', result: reply, num_turns: 1, duration_ms: 5, total_cost_usd: 0.001 });
