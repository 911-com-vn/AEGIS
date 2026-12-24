import { describe, expect, it } from 'vitest';
import { extractSecurityWarning } from '../../src/lib/security_warning';

describe('extractSecurityWarning', () => {
  it('reads agy.security.warning from option _meta', () => {
    expect(
      extractSecurityWarning([{ _meta: { 'agy.security.warning': { message: 'Runs shell command' } } }]),
    ).toBe('Runs shell command');
    expect(extractSecurityWarning([{ _meta: {} }])).toBeNull();
  });
});
