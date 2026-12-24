import type { ReactNode } from 'react';

/**
 * F17-Δ22 #411: Standardized RailPage frame (header + toolbar + body).
 */
export function RailPage({
  title,
  actions,
  toolbar,
  children,
}: {
  title: string;
  actions?: ReactNode;
  toolbar?: ReactNode;
  children: ReactNode;
}) {
  return (
    <div data-slot="rail-page" className="space-y-4">
      <div className="flex items-center justify-between gap-3 flex-wrap">
        <h1 className="text-2xl font-semibold">{title}</h1>
        {actions ? <div className="flex items-center gap-2 flex-wrap">{actions}</div> : null}
      </div>
      {toolbar ? <div className="flex items-center gap-2 flex-wrap">{toolbar}</div> : null}
      {children}
    </div>
  );
}
