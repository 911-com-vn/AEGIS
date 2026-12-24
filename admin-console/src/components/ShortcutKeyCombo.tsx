/**
 * F17-Δ11 #120: Platform-aware keyboard shortcut chip (⌘/⇧ on macOS, Ctrl+/Shift+ elsewhere).
 */
export function isMacPlatform(userAgent = typeof navigator !== 'undefined' ? navigator.userAgent : ''): boolean {
  return /Mac/i.test(userAgent);
}

export function formatShortcut(keys: string[], mac = isMacPlatform()): string {
  return keys
    .map((k) => {
      if (k === 'Mod') return mac ? '⌘' : 'Ctrl+';
      if (k === 'Shift') return mac ? '⇧' : 'Shift+';
      return k.toUpperCase();
    })
    .join('');
}

export function ShortcutKeyCombo({ keys }: { keys: string[] }) {
  return (
    <kbd
      data-slot="shortcut-combo"
      className="inline-flex items-center rounded border border-border bg-muted px-1.5 py-0.5 font-mono text-[10px] text-muted-foreground"
    >
      {formatShortcut(keys)}
    </kbd>
  );
}
