import type { ReactNode } from 'react';
import { cn } from '~/lib/cn';

/**
 * F17-Δ11 #107: SecuritySurface isolates trust/approval/destructive decisions
 * from custom theme overrides (adapted from Orca `SecuritySurface`).
 */
export function SecuritySurface({
  title,
  children,
  className,
}: {
  title?: string;
  children: ReactNode;
  className?: string;
}) {
  return (
    <section
      data-slot="security-surface"
      data-surface="security"
      className={cn('aegis-security-surface rounded-xl p-4 space-y-2', className)}
    >
      {title ? <div className="text-sm font-semibold">{title}</div> : null}
      {children}
    </section>
  );
}
