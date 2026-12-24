/**
 * F17-Δ12 #118: Compact floating live-run status pill (OpenBot Dynamic Island).
 */
export function DynamicIsland({
  activeRuns,
  label,
  onClick,
}: {
  activeRuns: number;
  label?: string;
  onClick?: () => void;
}) {
  if (activeRuns <= 0) return null;
  return (
    <button
      type="button"
      data-slot="dynamic-island"
      onClick={onClick}
      className="fixed bottom-9 right-4 z-40 inline-flex items-center gap-2 rounded-full bg-primary text-primary-foreground px-3.5 py-1.5 text-xs shadow-lg aegis-pressable"
    >
      <span className="h-2 w-2 rounded-full bg-emerald-400 animate-pulse" />
      <span>{label || `${activeRuns} run(s) active`}</span>
    </button>
  );
}
