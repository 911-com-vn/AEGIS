import { pickTopDynamicIsland, type IslandCandidate } from '~/lib/sync_wave_m';

/**
 * F17-Δ12 #118, F17-Δ17 #217, F17-Δ23 #376: Compact floating live-run status pill (OpenBot Dynamic Island).
 */
export function DynamicIsland({
  activeRuns,
  label,
  candidates,
  onClick,
}: {
  activeRuns: number;
  label?: string;
  candidates?: IslandCandidate[];
  onClick?: () => void;
}) {
  const top = candidates?.length ? pickTopDynamicIsland(candidates) : null;
  if (!top && activeRuns <= 0) return null;

  const toneClass =
    top?.priority === 'error'
      ? 'bg-destructive text-destructive-foreground'
      : top?.priority === 'approval'
        ? 'bg-amber-500 text-slate-950 font-medium'
        : 'bg-primary text-primary-foreground';
  const dotClass =
    top?.priority === 'error'
      ? 'bg-destructive-foreground'
      : top?.priority === 'approval'
        ? 'bg-slate-950'
        : 'bg-emerald-400';
  const text = label || top?.label || `${activeRuns} run(s) active`;

  return (
    <button
      type="button"
      data-slot="dynamic-island"
      data-priority={top?.priority ?? 'running'}
      onClick={onClick}
      className={`fixed bottom-20 md:bottom-10 right-4 z-40 inline-flex items-center gap-2 rounded-full px-3.5 py-1.5 text-xs shadow-lg aegis-pressable ${toneClass}`}
    >
      <span className={`h-2 w-2 rounded-full animate-pulse ${dotClass}`} />
      <span>{text}</span>
    </button>
  );
}
