import { describe, expect, it } from 'vitest';
import { followUpsRefetchInterval } from '~/components/FollowUpsPanel';

describe('followUpsRefetchInterval', () => {
  it('polls every 10s for active runs', () => {
    expect(followUpsRefetchInterval(false)).toBe(10_000);
    expect(followUpsRefetchInterval(undefined)).toBe(10_000);
  });

  it('stops polling for terminal runs', () => {
    expect(followUpsRefetchInterval(true)).toBe(false);
  });
});
