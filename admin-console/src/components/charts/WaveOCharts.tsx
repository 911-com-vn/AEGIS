// admin-console/src/components/charts/WaveOCharts.tsx — F17-Δ25 LIB_READY (#437, #452, #453, #454, #460):
// Zero-hex geometry helpers for daily usage, SLA trend baseline, ring chart, radial bar, composed bars.

export interface RingSlice {
  label: string;
  value: number;
  ratio: number;
}

export function computeRingSlices(entries: Array<{ label: string; value: number }>): RingSlice[] {
  const total = entries.reduce((sum, e) => sum + Math.max(0, e.value), 0);
  if (total <= 0) return entries.map((e) => ({ ...e, ratio: 0 }));
  return entries.map((e) => ({ ...e, ratio: Math.max(0, e.value) / total }));
}

export function computeTrendBaseline(values: number[], slaTarget: number) {
  return values.map((v, i) => ({ index: i, value: v, breachesSla: v > slaTarget }));
}

export function computeRadialBarPercent(remaining: number, total: number): number {
  if (total <= 0) return 0;
  return Math.max(0, Math.min(100, Math.round((remaining / total) * 100)));
}
