import { describe, expect, it } from 'vitest';
import { fuzzyScore } from '../../src/lib/quick_open';
import { isSafeVisualCardHTML } from '../../src/lib/visual_card';
import { formatPickedElementPrompt } from '../../src/lib/design_mode';
import { cleanupDictationText } from '../../src/lib/dictation_cleanup';

describe('Wave 5 & 6 console helpers (#93, #97, #99, #100)', () => {
  it('scores fuzzy quick-open matches', () => {
    expect(fuzzyScore('agy', 'node_agy_01')).toBeGreaterThan(fuzzyScore('xyz', 'node_agy_01'));
    expect(fuzzyScore('zzz', 'node_agy_01')).toBe(0);
  });
  it('blocks unsafe visual cards', () => {
    expect(isSafeVisualCardHTML('<div>ok</div>')).toBe(true);
    expect(isSafeVisualCardHTML('<script>alert(1)</script>')).toBe(false);
    expect(isSafeVisualCardHTML('<img onerror=alert(1)>')).toBe(false);
  });
  it('formats picked elements and cleans dictation', () => {
    expect(formatPickedElementPrompt({ selector: '#btn', tag: 'button', html: '<button>Go</button>' })).toContain('#btn');
    expect(cleanupDictationText('um, deploy   uh now')).toBe('deploy now');
  });
});
