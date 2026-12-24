/**
 * F17-Δ12 #128: Reference chip for inline file/run/node/work-item IDs.
 */
export function ReferenceChip({
  kind,
  value,
  onClick,
}: {
  kind: 'file' | 'run' | 'node' | 'work_item';
  value: string;
  onClick?: () => void;
}) {
  return (
    <button
      type="button"
      data-slot="reference-chip"
      onClick={onClick}
      className="inline-flex items-center gap-1 rounded border border-border bg-muted px-1.5 py-0.5 font-mono text-[11px] hover:bg-accent"
    >
      <span className="text-muted-foreground">{kind}:</span>
      <span>{value}</span>
    </button>
  );
}
