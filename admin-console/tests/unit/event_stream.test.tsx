import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, act } from '@testing-library/react';
import { EventStream } from '~/components/EventStream';

class FakeEventSource {
  static instances: FakeEventSource[] = [];
  listeners = new Map<string, Array<(ev: MessageEvent) => void>>();
  closed = false;
  onerror: (() => void) | null = null;
  constructor(public url: string) {
    FakeEventSource.instances.push(this);
  }
  addEventListener(type: string, fn: (ev: MessageEvent) => void) {
    const arr = this.listeners.get(type) ?? [];
    arr.push(fn);
    this.listeners.set(type, arr);
  }
  emit(type: string, data: unknown) {
    const ev = { type, data: JSON.stringify(data) } as MessageEvent;
    for (const fn of this.listeners.get(type) ?? []) fn(ev);
  }
  close() {
    this.closed = true;
  }
}

describe('EventStream component', () => {
  const origES = globalThis.EventSource;

  beforeEach(() => {
    FakeEventSource.instances = [];
    vi.stubGlobal('EventSource', FakeEventSource as unknown as typeof EventSource);
  });

  afterEach(() => {
    vi.stubGlobal('EventSource', origES);
  });

  it('renders auth_probe, stdout (messages & line), and completed events with occurred_at', () => {
    render(<EventStream url="/api/v1/runs/run_1/events?access_token=abc" />);
    expect(screen.getByText(/Waiting for events/i)).toBeInTheDocument();

    const es = FakeEventSource.instances[0];
    act(() => {
      es.emit('auth_probe', {
        seq: 1,
        type: 'auth_probe',
        occurred_at: '2026-12-23T15:09:35.208Z',
        status: 'authenticated',
        detail: 'claude auth status JSON.loggedIn=true',
      });
      es.emit('stdout', {
        seq: 2,
        type: 'stdout',
        occurred_at: '2026-12-23T15:09:55.835Z',
        messages: [{ role: 'assistant', content: 'AEGIS_CLAUDE_OK' }],
      });
      es.emit('completed', {
        seq: 3,
        type: 'completed',
        occurred_at: '2026-12-23T15:09:58.810Z',
        status: 'COMPLETED',
        exit_code: 0,
        attempts: 1,
      });
    });

    expect(screen.queryByText(/Waiting for events/i)).not.toBeInTheDocument();
    expect(screen.getByText('auth_probe')).toBeInTheDocument();
    expect(screen.getByText(/loggedIn=true/)).toBeInTheDocument();
    expect(screen.getByText(/assistant: AEGIS_CLAUDE_OK/)).toBeInTheDocument();
    expect(screen.getByText('completed')).toBeInTheDocument();
    expect(screen.queryByText(/Invalid Date/)).not.toBeInTheDocument();
  });

  it('coalesces consecutive thinking_tokens into 1 live-updating row and formats tool/result blocks', async () => {
    const { container } = render(<EventStream url="/api/v1/runs/run_2/events?access_token=abc" />);
    const es = FakeEventSource.instances[0];
    act(() => {
      es.emit('stdout', {
        seq: 1,
        type: 'stdout',
        occurred_at: '2027-01-02T10:00:00Z',
        line: '[claude-code:unrecognized_model] {"model":"MiniMax-M4[1m]","query_source":"sdk"}',
      });
      for (let i = 1; i <= 50; i += 1) {
        es.emit('stdout', {
          seq: i + 1,
          type: 'stdout',
          occurred_at: '2027-01-02T10:00:01Z',
          line: JSON.stringify({
            type: 'system',
            subtype: 'thinking_tokens',
            estimated_tokens: i * 5,
            estimated_tokens_delta: 5,
            session_id: 'sess-1',
          }),
        });
      }
      es.emit('stdout', {
        seq: 60,
        type: 'stdout',
        occurred_at: '2027-01-02T10:00:05Z',
        line: JSON.stringify({
          type: 'assistant',
          message: {
            content: [
              { type: 'tool_use', name: 'Bash', input: { command: 'node --test', description: 'Run unit tests' } },
            ],
          },
        }),
      });
    });

    // Wait for the 16ms status transaction batch flush; all 50 thinking_tokens collapse into 1 single DOM block
    expect(await screen.findByText('250 tokens')).toBeInTheDocument();
    expect(container.querySelectorAll('[data-block="thinking"]').length).toBe(1);
    expect(screen.getByText(/\+5 · 50 updates/)).toBeInTheDocument();
    expect(screen.getByText(/Custom model active: MiniMax-M4\[1m\]/)).toBeInTheDocument();
    expect(screen.getByText('Tool · Bash')).toBeInTheDocument();
    expect(screen.getByText('Run unit tests')).toBeInTheDocument();
  });
});
