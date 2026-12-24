import type { ReactNode } from 'react';

/**
 * F17-Δ12 #115: Orca SettingsGroup density layout (max 720px column, 44px min row).
 */
export function SettingsGroup({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section data-slot="settings-group" className="max-w-[720px] space-y-2">
      <h3 className="text-[15px] font-semibold">{title}</h3>
      <div className="rounded-xl border border-border bg-card divide-y divide-border px-5">
        {children}
      </div>
    </section>
  );
}

export function SettingsRow({
  label,
  help,
  control,
}: {
  label: string;
  help?: string;
  control: ReactNode;
}) {
  return (
    <div className="min-h-[44px] py-2.5 flex items-center justify-between gap-4">
      <div className="min-w-0">
        <div className="text-sm">{label}</div>
        {help ? <div className="text-[12.5px] text-muted-foreground">{help}</div> : null}
      </div>
      <div className="min-w-0 max-w-[65%] flex justify-end">{control}</div>
    </div>
  );
}
