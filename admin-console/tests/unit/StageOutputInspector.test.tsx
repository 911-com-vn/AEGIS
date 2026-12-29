import { render, screen, fireEvent } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { StageOutputInspector } from '../../src/components/StageOutputInspector';

describe('StageOutputInspector (DF-25)', () => {
  it('renders small output inline without large payload warning', () => {
    render(<StageOutputInspector stageName="plan" output={{ ok: true }} />);
    expect(screen.queryByRole('alert')).toBeNull();
    expect(screen.getByText(/"ok": true/)).toBeInTheDocument();
  });

  it('shows LargeDataAlert above threshold and expands on demand', () => {
    const big = 'A'.repeat(6000);
    render(<StageOutputInspector stageName="build" output={big} largeThresholdBytes={1024} />);
    expect(screen.getByRole('alert')).toHaveTextContent(/Large payload/i);
    fireEvent.click(screen.getByRole('button', { name: /Render full output/i }));
    expect(screen.queryByRole('alert')).toBeNull();
  });
});
