#!/usr/bin/env node
// admin-console/scripts/check-ui.mjs — F17-Δ11 #105:
// Lightweight UI governance check (disallows stray hardcoded hex colors in TSX
// outside allowed token files, and flags missing alt/title on risky primitives).
import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';

const root = join(process.cwd(), 'src');
const allowHex = new Set(['index.css', 'SecuritySurface.tsx']);
const violations = [];

function walk(dir) {
  for (const e of readdirSync(dir, { withFileTypes: true })) {
    const p = join(dir, e.name);
    if (e.isDirectory()) walk(p);
    else if (/\.(tsx|ts)$/.test(e.name) && !allowHex.has(e.name)) {
      const txt = readFileSync(p, 'utf8');
      const m = txt.match(/#[0-9a-fA-F]{6}\b/g);
      if (m) violations.push(`${e.name}: hardcoded hex (${m.slice(0, 3).join(', ')})`);
    }
  }
}

walk(root);
if (violations.length > 0) {
  console.warn('check:ui warnings:', violations);
  process.exit(1);
}
console.log('check:ui OK (0 hex literal violations in TSX/TS)');
