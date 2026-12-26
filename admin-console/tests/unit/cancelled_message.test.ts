import { describe, expect, it } from 'vitest';
import { cancelledMessage } from '~/api/runs';

describe('cancelledMessage', () => {
  const res = { run_id: 'run_1', status: 'CANCELLED', cancelled: true, already_terminal: false };
  it('counts the runs stopped along with it', () => {
    expect(cancelledMessage(res)).toBe('Cancelled run run_1');
    expect(cancelledMessage({ ...res, children_cancelled: ['a'] })).toBe('Cancelled run run_1 and 1 run it started');
    expect(cancelledMessage({ ...res, children_cancelled: ['a', 'b'] })).toBe('Cancelled run run_1 and 2 runs it started');
  });
});
