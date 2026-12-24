import { describe, expect, it } from 'vitest';
import { formatDiffAnnotationsPrompt } from '../../src/lib/diff_annotations';
import { fitDimensionsForAgent, hasNoVisiblePixel } from '../../src/lib/image_redact';

describe('diff_annotations & image_fit', () => {
  it('formats inline diff notes for steer/follow-up', () => {
    const p = formatDiffAnnotationsPrompt([{ file: 'a.go', line: 12, comment: 'check nil' }]);
    expect(p).toContain('a.go:12 — check nil');
  });

  it('fits dimensions to 2048px edge and detects blank RGBA images', () => {
    expect(fitDimensionsForAgent(4096, 2048)).toEqual({ width: 2048, height: 1024, scale: 0.5 });
    expect(hasNoVisiblePixel(new Uint8Array([0, 0, 0, 0, 255, 255, 255, 0]))).toBe(true);
    expect(hasNoVisiblePixel(new Uint8Array([0, 0, 0, 255]))).toBe(false);
  });
});
