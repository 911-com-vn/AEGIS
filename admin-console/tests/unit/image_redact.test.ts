import { describe, expect, it } from 'vitest';
import { clampRect, translateRedactRectsToCrop } from '../../src/lib/image_redact';

describe('image_redact', () => {
  it('clamps rects within image bounds', () => {
    expect(clampRect({ x: -10, y: 20, width: 500, height: 100 }, 200, 100)).toEqual({
      x: 0,
      y: 20,
      width: 200,
      height: 80,
    });
  });

  it('translates redaction masks into cropped frame coordinates', () => {
    const masks = translateRedactRectsToCrop(
      { x: 100, y: 50, width: 300, height: 200 },
      [
        { x: 120, y: 70, width: 40, height: 20 },
        { x: 0, y: 0, width: 50, height: 20 }, // outside crop -> dropped
      ],
    );
    expect(masks).toEqual([{ x: 20, y: 20, width: 40, height: 20 }]);
  });
});
