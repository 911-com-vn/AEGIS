/**
 * F17-Δ17 #226: Compact SVG radial progress gauge (zero hex literals — uses currentColor).
 */
export function RadialProgress({
  value,
  max = 10,
  size = 24,
  label,
}: {
  value: number;
  max?: number;
  size?: number;
  label?: string;
}) {
  const safeMax = max > 0 ? max : 1;
  const pct = Math.max(0, Math.min(1, value / safeMax));
  const r = (size - 4) / 2;
  const c = 2 * Math.PI * r;
  const dash = c * (1 - pct);
  return (
    <span
      data-slot="radial-progress"
      className="inline-flex items-center gap-1.5 text-xs"
      title={label ?? `${value}/${max}`}
    >
      <svg width={size} height={size} viewBox={`0 0 ${size} ${size}`} aria-hidden="true">
        <circle
          cx={size / 2}
          cy={size / 2}
          r={r}
          fill="none"
          stroke="currentColor"
          className="text-muted-foreground/25"
          strokeWidth={3}
        />
        <circle
          cx={size / 2}
          cy={size / 2}
          r={r}
          fill="none"
          stroke="currentColor"
          className={pct > 0.85 ? 'text-destructive' : pct > 0 ? 'text-primary' : 'text-muted-foreground/40'}
          strokeWidth={3}
          strokeDasharray={c}
          strokeDashoffset={dash}
          strokeLinecap="round"
          transform={`rotate(-90 ${size / 2} ${size / 2})`}
        />
      </svg>
      <span className="tabular-nums">{value}</span>
    </span>
  );
}
