// admin-console/src/lib/stream_formatter.ts — Pure parser & coalescer for
// Claude Code stream-json NDJSON and AEGIS native SSE events.

export type BlockTone = 'violet' | 'sky' | 'emerald' | 'amber' | 'red' | 'indigo' | 'slate';

export type DisplayBlock =
  | {
      kind: 'thinking';
      key: string;
      firstTs: string;
      lastTs: string;
      tokens: number;
      lastDelta: number;
      ticks: number;
      sessionId?: string;
    }
  | {
      kind: 'tool_use';
      key: string;
      ts: string;
      toolName: string;
      summary: string;
      inputJson: string;
    }
  | {
      kind: 'tool_result';
      key: string;
      ts: string;
      isError: boolean;
      preview: string;
      fullText: string;
      lineCount: number;
    }
  | {
      kind: 'assistant';
      key: string;
      ts: string;
      text: string;
    }
  | {
      kind: 'result';
      key: string;
      ts: string;
      isError: boolean;
      text: string;
      costUsd?: number;
      turns?: number;
      durationMs?: number;
      cacheReadTokens?: number;
      inputTokens?: number;
      outputTokens?: number;
    }
  | {
      kind: 'notice';
      key: string;
      ts: string;
      label: string;
      detail: string;
    }
  | {
      kind: 'event';
      key: string;
      ts: string;
      type: string;
      tone: BlockTone;
      badge: string;
      body: string;
      rawEvent: Record<string, unknown>;
      flatIdx: number;
    };

export interface StreamEventLike {
  seq?: number;
  type: string;
  ts?: string;
  occurred_at?: string;
  line?: string;
  text?: string;
  delta?: string;
  detail?: string;
  status?: string;
  error?: string;
  tool?: string;
  input?: string;
  [key: string]: unknown;
}

function summarizeToolInput(name: string, input: unknown): string {
  if (!input || typeof input !== 'object') return '';
  const obj = input as Record<string, unknown>;
  if (typeof obj.description === 'string' && obj.description.trim()) return obj.description.trim();
  if (typeof obj.command === 'string' && obj.command.trim()) {
    const cmd = obj.command.trim();
    return cmd.length > 90 ? `${cmd.slice(0, 90)}…` : cmd;
  }
  if (typeof obj.file_path === 'string' && obj.file_path.trim()) return obj.file_path.trim();
  if (typeof obj.path === 'string' && obj.path.trim()) return obj.path.trim();
  if (typeof obj.pattern === 'string' && obj.pattern.trim()) return `${name} ${obj.pattern.trim()}`;
  return '';
}

function extractTextFromToolResult(content: unknown): string {
  if (typeof content === 'string') return content;
  if (Array.isArray(content)) {
    return content
      .map((part) => {
        if (typeof part === 'string') return part;
        if (part && typeof part === 'object' && typeof (part as { text?: unknown }).text === 'string') {
          return (part as { text: string }).text;
        }
        return JSON.stringify(part);
      })
      .join('\n');
  }
  return content !== undefined ? JSON.stringify(content) : '';
}

export function toneForEvent(e: StreamEventLike): { tone: BlockTone; badge: string } {
  const t = e.type || 'message';
  if (t === 'completed' || t === 'run.completed') {
    const hv = e.harness_verify as { passed?: boolean } | undefined;
    if (hv && hv.passed === false) return { tone: 'amber', badge: 'completed (verify failed)' };
    return { tone: 'emerald', badge: t };
  }
  if (t === 'failed' || t === 'run.failed' || t === 'orphaned' || t === 'stderr' || e.error) {
    return { tone: 'red', badge: t };
  }
  if (t === 'retry' || t === 'retryUpdate' || t === 'recovery' || t === 'cancelled' || t === 'run.cancelled') {
    return { tone: 'amber', badge: t };
  }
  if (t === 'run.note' || t === 'run.tool.invoked') {
    const kind = typeof e.kind === 'string' ? e.kind : '';
    return { tone: 'indigo', badge: kind ? `${t}:${kind}` : t };
  }
  if (t === 'started' || t === 'run.started' || t === 'auth_probe') {
    return { tone: 'slate', badge: t };
  }
  return { tone: 'slate', badge: t };
}

/**
 * Parse a list of raw SSE events into structured, color-coded DisplayBlocks.
 * Consecutive Claude Code `thinking_tokens` frames are coalesced into a single
 * live-updating row instead of flooding the viewport with dozens of JSON lines.
 */
export function buildDisplayBlocks(
  events: StreamEventLike[],
  renderFallbackBody: (e: StreamEventLike) => string,
): { blocks: DisplayBlock[]; totalThinkingTokens: number } {
  const blocks: DisplayBlock[] = [];
  let totalThinkingTokens = 0;

  for (let i = 0; i < events.length; i += 1) {
    const e = events[i];
    const ts = e.ts || e.occurred_at || '';
    const keyBase = String(e.seq ?? i);

    // 1. Parse Claude Code stream-json / diagnostic notices inside stdout/stderr lines.
    if ((e.type === 'stdout' || e.type === 'stderr') && typeof e.line === 'string' && e.line.trim()) {
      const trimmed = e.line.trim();

      // Suppress noisy Claude CLI model/connector notices into a compact 1-line notice pill.
      if (trimmed.startsWith('[claude-code:unrecognized_model]')) {
        const m = trimmed.match(/"model"\s*:\s*"([^"]+)"/);
        blocks.push({
          kind: 'notice',
          key: `notice-${keyBase}`,
          ts,
          label: 'model',
          detail: m ? `Custom model active: ${m[1]}` : trimmed,
        });
        continue;
      }
      if (trimmed.startsWith('⚠ claude.ai connectors are disabled')) {
        blocks.push({
          kind: 'notice',
          key: `notice-${keyBase}`,
          ts,
          label: 'auth',
          detail: 'API token auth active (claude.ai connectors skipped)',
        });
        continue;
      }

      if (trimmed.startsWith('{') && trimmed.endsWith('}')) {
        try {
          const obj = JSON.parse(trimmed) as Record<string, unknown>;

          // 1a. Coalesce consecutive `thinking_tokens` ticks into 1 single updating row!
          if (obj.type === 'system' && obj.subtype === 'thinking_tokens') {
            const est = Number(obj.estimated_tokens ?? 0);
            const delta = Number(obj.estimated_tokens_delta ?? 0);
            const sid = typeof obj.session_id === 'string' ? obj.session_id : undefined;
            if (est > totalThinkingTokens) totalThinkingTokens = est;
            const prev = blocks[blocks.length - 1];
            if (prev && prev.kind === 'thinking') {
              prev.tokens = Math.max(prev.tokens, est);
              prev.lastDelta = delta;
              prev.ticks += 1;
              prev.lastTs = ts || prev.lastTs;
            } else {
              blocks.push({
                kind: 'thinking',
                key: `think-${keyBase}`,
                firstTs: ts,
                lastTs: ts,
                tokens: est,
                lastDelta: delta,
                ticks: 1,
                sessionId: sid,
              });
            }
            continue;
          }

          // 1b. Session init frame
          if (obj.type === 'system' && obj.subtype === 'init') {
            const model = typeof obj.model === 'string' ? obj.model : 'default';
            const tools = Array.isArray(obj.tools) ? obj.tools.length : 0;
            blocks.push({
              kind: 'notice',
              key: `init-${keyBase}`,
              ts,
              label: 'session init',
              detail: `model=${model}${tools ? ` · ${tools} tools` : ''}`,
            });
            continue;
          }

          // 1c. Assistant message (text & tool_use blocks)
          if (obj.type === 'assistant' && obj.message && typeof obj.message === 'object') {
            const content = (obj.message as { content?: unknown }).content;
            if (Array.isArray(content) && content.length > 0) {
              let emitted = false;
              content.forEach((part, pIdx) => {
                if (!part || typeof part !== 'object') return;
                const p = part as Record<string, unknown>;
                if (p.type === 'tool_use') {
                  const name = typeof p.name === 'string' ? p.name : 'Tool';
                  blocks.push({
                    kind: 'tool_use',
                    key: `tool-${keyBase}-${pIdx}`,
                    ts,
                    toolName: name,
                    summary: summarizeToolInput(name, p.input),
                    inputJson: JSON.stringify(p.input ?? {}, null, 2),
                  });
                  emitted = true;
                } else if (p.type === 'text' && typeof p.text === 'string' && p.text.trim()) {
                  blocks.push({
                    kind: 'assistant',
                    key: `asst-${keyBase}-${pIdx}`,
                    ts,
                    text: p.text.trim(),
                  });
                  emitted = true;
                }
              });
              if (emitted) continue;
            }
          }

          // 1d. User tool_result frame
          if (obj.type === 'user' && obj.message && typeof obj.message === 'object') {
            const content = (obj.message as { content?: unknown }).content;
            if (Array.isArray(content) && content.length > 0) {
              let emitted = false;
              content.forEach((part, pIdx) => {
                if (!part || typeof part !== 'object') return;
                const p = part as Record<string, unknown>;
                if (p.type === 'tool_result') {
                  const fullText = extractTextFromToolResult(p.content).trim();
                  const lines = fullText ? fullText.split(/\r?\n/) : [];
                  const isError =
                    Boolean(p.is_error) ||
                    /^Exit code [1-9]/m.test(fullText);
                  blocks.push({
                    kind: 'tool_result',
                    key: `tres-${keyBase}-${pIdx}`,
                    ts,
                    isError,
                    preview: lines.slice(0, 2).join('\n'),
                    fullText,
                    lineCount: lines.length,
                  });
                  emitted = true;
                }
              });
              if (emitted) continue;
            }
          }

          // 1e. Final Result frame
          if (obj.type === 'result') {
            const usage = (obj.usage as Record<string, unknown> | undefined) ?? {};
            blocks.push({
              kind: 'result',
              key: `res-${keyBase}`,
              ts,
              isError: Boolean(obj.is_error),
              text: typeof obj.result === 'string' ? obj.result : '',
              costUsd: typeof obj.total_cost_usd === 'number' ? obj.total_cost_usd : undefined,
              turns: typeof obj.num_turns === 'number' ? obj.num_turns : undefined,
              durationMs: typeof obj.duration_ms === 'number' ? obj.duration_ms : undefined,
              inputTokens: typeof usage.input_tokens === 'number' ? usage.input_tokens : undefined,
              outputTokens: typeof usage.output_tokens === 'number' ? usage.output_tokens : undefined,
              cacheReadTokens: typeof usage.cache_read_input_tokens === 'number' ? usage.cache_read_input_tokens : undefined,
            });
            continue;
          }
        } catch {
          // Non-JSON stdout line -> fall through to standard event card
        }
      }
    }

    // 2. Standard AEGIS native event (auth_probe, completed, failed, run.note, plain stdout)
    const { tone, badge } = toneForEvent(e);
    blocks.push({
      kind: 'event',
      key: `ev-${keyBase}`,
      ts,
      type: e.type,
      tone,
      badge,
      body: renderFallbackBody(e),
      rawEvent: e,
      flatIdx: i,
    });
  }

  return { blocks, totalThinkingTokens };
}
