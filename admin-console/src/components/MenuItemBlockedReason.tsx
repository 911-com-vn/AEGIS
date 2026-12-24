/**
 * F17-Δ16 #204: Explains why a control/option is disabled instead of leaving
 * operators guessing.
 */
export function MenuItemBlockedReason({ reason }: { reason?: string }) {
  if (!reason) return null;
  return (
    <span data-slot="menu-blocked-reason" className="text-[11px] text-muted-foreground">
      {reason}
    </span>
  );
}
