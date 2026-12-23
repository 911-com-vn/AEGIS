import test from 'node:test';
import assert from 'node:assert/strict';
import { clampFrameDimensions, isCuaAllowed, mapPointerBack } from '../executors/cua_driver.mjs';

test('cua_driver enforces opt-in label and maps scaled coordinates accurately', () => {
  assert.equal(isCuaAllowed(['engine:claude']), false);
  assert.equal(isCuaAllowed(['engine:claude', 'cap:computer-use']), true);

  const meta = clampFrameDimensions(3136, 1568, 1568);
  assert.equal(meta.scaledWidth, 1568);
  assert.equal(meta.scaledHeight, 784);
  assert.equal(meta.scale, 0.5);

  const pt = mapPointerBack(784, 392, meta);
  assert.deepEqual(pt, { x: 1568, y: 784 });
});
