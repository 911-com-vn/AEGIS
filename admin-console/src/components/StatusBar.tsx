import { t, type Locale } from '~/i18n/messages';

/**
 * F17-Δ11 #117 & F17-Δ17 #240: Compact bottom status bar (Orca status-bar pattern + en/vi i18n).
 */
export function StatusBar({
  attentionCount,
  route,
  online = true,
  locale = 'en',
}: {
  attentionCount: number;
  route: string;
  online?: boolean;
  locale?: Locale;
}) {
  return (
    <footer
      data-slot="status-bar"
      className="h-7 border-t border-border px-4 flex items-center justify-between text-xs text-muted-foreground"
      style={{ backgroundColor: 'var(--shell-frame)' }}
    >
      <div className="flex items-center gap-3">
        <span className="inline-flex items-center gap-1.5">
          <span className={`h-2 w-2 rounded-full ${online ? 'bg-emerald-500' : 'bg-destructive'}`} />
          {online ? t(locale, 'status.connected') : t(locale, 'status.disconnected')}
        </span>
        <span className="font-mono">{route}</span>
      </div>
      <div>
        {attentionCount > 0 ? `${attentionCount} ${t(locale, 'status.needing_attention')}` : t(locale, 'status.no_attention')}
      </div>
    </footer>
  );
}
