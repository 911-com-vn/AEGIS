// node-daemon/executors/browser_use.mjs — Integration of browser-use Python library into AEGIS node-daemon.
// Spawns .venv/bin/python node-daemon/executors/browser_use_run.py with the prompt
// and streams output events to onEvent.

import { spawn } from 'node:child_process';
import { resolve, join } from 'node:path';
import { existsSync } from 'node:fs';

export async function runBrowserUse(prompt, onEvent, opts = {}) {
  const rootDir = resolve(import.meta.dirname, '../..');
  const pythonBin = join(rootDir, '.venv', 'bin', 'python');
  const runnerScript = join(rootDir, 'node-daemon', 'executors', 'browser_use_run.py');

  if (!existsSync(pythonBin)) {
    onEvent({ kind: 'error', error: 'Virtual environment .venv not found. Run uv venv && uv pip install browser-use playwright.' });
    onEvent({ kind: 'eof', code: 1 });
    return;
  }

  const env = { ...process.env, ...opts.env };
  const child = spawn(pythonBin, [runnerScript, prompt], {
    cwd: opts.workdir || rootDir,
    env,
  });

  child.stdout.on('data', (chunk) => {
    const lines = chunk.toString('utf8').split('\n');
    for (const line of lines) {
      if (line) onEvent({ kind: 'stdout', line });
    }
  });

  child.stderr.on('data', (chunk) => {
    const lines = chunk.toString('utf8').split('\n');
    for (const line of lines) {
      if (line) onEvent({ kind: 'stderr', line });
    }
  });

  child.on('close', (code) => {
    onEvent({ kind: 'eof', code: code ?? 0 });
  });

  child.on('error', (err) => {
    onEvent({ kind: 'error', error: err.message });
    onEvent({ kind: 'eof', code: 1 });
  });
}
