import { type ReactNode, useEffect, useRef, useState } from 'react';

export interface MeasuredSize {
  width: number;
  height: number;
}

/**
 * F17-Δ16 #223: ResizeObserver wrapper preventing 0x0 or overflowing charts.
 */
export function ChartSize({
  className,
  children,
}: {
  className?: string;
  children: (size: MeasuredSize) => ReactNode;
}) {
  const ref = useRef<HTMLDivElement>(null);
  const [size, setSize] = useState<MeasuredSize>({ width: 0, height: 0 });

  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    if (typeof ResizeObserver === 'undefined') {
      setSize({ width: 640, height: 240 });
      return;
    }
    const ro = new ResizeObserver((entries) => {
      const rect = entries[0]?.contentRect;
      if (rect && rect.width > 0) {
        setSize({ width: Math.floor(rect.width), height: Math.floor(rect.height) });
      }
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  return (
    <div ref={ref} data-slot="chart-size" className={className}>
      {size.width > 0 ? children(size) : null}
    </div>
  );
}
