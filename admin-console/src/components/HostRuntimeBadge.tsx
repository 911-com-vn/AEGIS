/**
 * F17-Δ12 #150 & F17-Δ25 #466: Runtime host badge (Docker / WSL / Host) + provider shape marker for node cards.
 */
export function HostRuntimeBadge({ labels }: { labels?: string[] }) {
  const set = new Set((labels ?? []).map((l) => l.toLowerCase()));
  const mode = set.has('docker') ? 'Docker' : set.has('wsl') ? 'WSL' : 'Host';
  const acp = set.has('acp');
  const dotTone = set.has('docker')
    ? 'bg-sky-500 rounded-sm'
    : set.has('wsl')
      ? 'bg-amber-500 rotate-45'
      : 'bg-emerald-500 rounded-full';
  return (
    <span
      data-slot="host-runtime-badge"
      className="inline-flex items-center gap-1 rounded-full border border-border bg-muted px-2 py-0.5 text-[10px] font-medium uppercase tracking-wider text-muted-foreground"
    >
      <span aria-hidden="true" className={`inline-block h-1.5 w-1.5 ${dotTone}`} />
      {mode}
      {acp ? ' · ACP' : ''}
    </span>
  );
}
