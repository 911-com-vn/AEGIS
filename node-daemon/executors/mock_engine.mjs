// node-daemon/executors/mock_engine.mjs - the keyless test engine
// (F-learnings Task 10, learned from OpenHands playwright.mock-llm configs).
//
// A deterministic, scripted engine that walks the SAME onAgentEvent contract
// the real engines walk ({kind:'stdout', event:{...}} ... {kind:'eof', code}),
// so integration tests can exercise the full dispatch pipeline (envelope,
// seq monotonicity, terminal event) without any API key or network.
//
// Script: AEGIS_MOCK_SCRIPT = JSON array of event objects. Each element is
// forwarded verbatim as e.event; an unparsable/absent script falls back to
// the default three-event script (delta, tool.invoked, approval.requested).
// The engine is only reachable when a dispatch explicitly asks for
// engine=mock - the daemon special-cases it before placement routing.

function parseScript(raw) {
  if (!raw) return [];
  try {
    const arr = JSON.parse(raw);
    return Array.isArray(arr) ? arr : [];
  } catch {
    return []; // robust: a malformed script must not fail the test run
  }
}

function defaultScript(prompt) {
  const head = String(prompt ?? '').slice(0, 80);
  return [
    { type: 'run.output.delta', text: 'mock: received prompt (' + head + ')' },
    { type: 'run.tool.invoked', tool_name: 'read_file', args_digest: 'mock' },
    { type: 'run.approval.requested', risk: 'read', command_preview: 'mock' },
  ];
}

// Drive the daemon's onAgentEvent contract exactly like a real engine:
// stdout events first, then exactly one terminal eof with exit code 0.
export function runMockEngine(prompt, onAgentEvent, opts = {}) {
  const script = parseScript(opts.env?.AEGIS_MOCK_SCRIPT ?? process.env.AEGIS_MOCK_SCRIPT);
  const events = script.length > 0 ? script : defaultScript(prompt);
  for (const ev of events) {
    onAgentEvent({ kind: 'stdout', event: ev });
  }
  onAgentEvent({ kind: 'eof', code: 0 });
  return events.length;
}
