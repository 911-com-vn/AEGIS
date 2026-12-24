// admin-console/src/components/charts/WaveGCharts.tsx — F17-Δ17 LIB_READY:
// Minimal, zero-hex SVG chart primitives inspired by OpenBot packages/charts:
// #221 brush range, #222 crosshair sync, #224 Gantt bars, #225 heatmap cells,
// #227 funnel ratios, #228 ticker ring buffer, #230 validated ChatChart spec.

export function clampBrushRange(start: number, end: number, length: number): [number, number] {
  if (length <= 0) return [0, 0];
  const s = Math.max(0, Math.min(length - 1, Math.min(start, end)));
  const e = Math.max(s, Math.min(length - 1, Math.max(start, end)));
  return [s, e];
}

export function createChartSyncBus() {
  const listeners = new Set<(index: number | null) => void>();
  return {
    subscribe(fn: (index: number | null) => void) {
      listeners.add(fn);
      return () => {
        listeners.delete(fn);
      };
    },
    publish(index: number | null) {
      for (const fn of listeners) fn(index);
    },
  };
}

export interface GanttBar {
  id: string;
  label: string;
  startMs: number;
  endMs: number;
}

export function computeGanttBars(bars: GanttBar[]) {
  if (bars.length === 0) return [];
  const min = Math.min(...bars.map((b) => b.startMs));
  const max = Math.max(...bars.map((b) => b.endMs), min + 1);
  const span = max - min;
  return bars.map((b) => ({
    ...b,
    leftPct: ((b.startMs - min) / span) * 100,
    widthPct: Math.max(1, ((b.endMs - b.startMs) / span) * 100),
  }));
}

export function computeHeatmapIntensity(value: number, max: number): number {
  if (!Number.isFinite(value) || value <= 0 || !Number.isFinite(max) || max <= 0) return 0;
  return Math.min(1, value / max);
}

export function computeFunnelStages(stages: Array<{ label: string; count: number }>) {
  const top = stages[0]?.count ?? 0;
  return stages.map((s) => ({
    ...s,
    ratio: top > 0 ? Math.max(0, Math.min(1, s.count / top)) : 0,
  }));
}

export function pushTickerPoint(series: number[], next: number, maxPoints = 60): number[] {
  const updated = [...series, next];
  return updated.length > maxPoints ? updated.slice(updated.length - maxPoints) : updated;
}

export interface ChatChartSpec {
  kind: 'bar' | 'line';
  title?: string;
  labels: string[];
  values: number[];
}

export function parseChatChartSpec(raw: unknown): ChatChartSpec | null {
  if (!raw || typeof raw !== 'object') return null;
  const o = raw as Record<string, unknown>;
  if (o.kind !== 'bar' && o.kind !== 'line') return null;
  if (!Array.isArray(o.labels) || !Array.isArray(o.values)) return null;
  if (o.labels.length !== o.values.length || o.labels.length === 0) return null;
  if (!o.labels.every((l) => typeof l === 'string')) return null;
  if (!o.values.every((v) => typeof v === 'number' && Number.isFinite(v))) return null;
  return {
    kind: o.kind,
    title: typeof o.title === 'string' ? o.title : undefined,
    labels: o.labels as string[],
    values: o.values as number[],
  };
}
