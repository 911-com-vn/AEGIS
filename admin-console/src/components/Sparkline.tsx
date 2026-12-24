/**
 * F17-Δ22 #451: Inline zero-hex SVG Sparkline (uses currentColor).
 */
export function Sparkline({
  values,
  width = 56,
  height = 18,
  label,
}: {
  values: number[];
  width?: number;
  height?: number;
  label?: string;
}) {
  const safe = values.length > 0 ? values : [0, 0];
  const min = Math.min(...safe);
  const max = Math.max(...safe, min + 1);
  const stepX = safe.length > 1 ? width / (safe.length - 1) : width;
  const points = safe
    .map((v, i) => {
      const x = (i * stepX).toFixed(1);
      const y = (height - 2 - ((v - min) / (max - min)) * (height - 4)).toFixed(1);
      return `${x},${y}`;
    })
    .join(' ');
  return (
    <svg
      data-slot="sparkline"
      width={width}
      height={height}
      viewBox={`0 0 ${width} ${height}`}
      className="text-primary/70 inline-block align-middle"
      aria-label={label ?? 'sparkline'}
    >
      <polyline
        fill="none"
        stroke="currentColor"
        strokeWidth="1.5"
        strokeLinecap="round"
        strokeLinejoin="round"
        points={points}
      />
    </svg>
  );
}
