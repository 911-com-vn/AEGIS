/**
 * F17-Δ12 #150: Runtime host badge (Docker / WSL / Host) for node cards.
 */
export function HostRuntimeBadge({ labels }: { labels?: string[] }) {
  const set = new Set((labels ?? []).map((l) => l.toLowerCase()));
  const mode = set.has('docker') ? 'Docker' : set.has('wsl') ? 'WSL' : 'Host';
  const acp = set.has('acp');
  return (
    <span
      data-slot="host-runtime-badge"
      className="inline-flex items-center gap-1 rounded-full border border-border bg-muted px-2 py-0.5 text-[10px] font-medium uppercase tracking-wider text-muted-foreground"
    >
      {mode}
      {acp ? ' · ACP' : ''}
    </span>
  );
}
