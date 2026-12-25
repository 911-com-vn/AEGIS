// Stand-in for the Claude CLI: answers in stream-json, the way the real one
// does under the daemon. The stage prompt decides the reply.
const prompt = process.env.AEGIS_PROMPT || '';
const stage = (prompt.match(/^(Write the specification\.|Implement the specification\.)$/m) || [])[1] ?? 'unknown';
const reply = 'Working.\n```aegis-output\n' + JSON.stringify({ summary: `did: ${stage}`, outputs: {} }) + '\n```';
const out = (o) => process.stdout.write(JSON.stringify(o) + '\n');
out({ type: 'system', subtype: 'init', model: 'fake', tools: [] });
out({ type: 'assistant', message: { content: [{ type: 'text', text: reply }] } });
out({ type: 'result', subtype: 'success', result: reply, num_turns: 1, duration_ms: 5, total_cost_usd: 0.001 });
