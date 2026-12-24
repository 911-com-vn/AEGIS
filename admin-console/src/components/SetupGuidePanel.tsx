import { Badge } from '~/components/ui/badge';
import { SettingsGroup, SettingsRow } from '~/components/SettingsGroup';
import type { SystemCapabilities } from '~/api/system';

/**
 * F17-Δ16 #249: Live environment readiness checklist (adapted from Orca setup-guide).
 */
export function SetupGuidePanel({
  caps,
  activeNodeCount,
}: {
  caps: SystemCapabilities;
  activeNodeCount: number;
}) {
  const checks = [
    { label: 'Active worker nodes', ok: activeNodeCount > 0, detail: `${activeNodeCount} active` },
    { label: 'Follow-up queue wired', ok: caps.followup_wired, detail: caps.followup_wired ? 'ready' : 'off' },
    { label: 'Approval cards store', ok: caps.cards_wired, detail: caps.cards_wired ? 'ready' : 'off' },
    { label: 'Telemetry privacy guard', ok: !caps.telemetry_enabled, detail: caps.telemetry_enabled ? 'on' : 'off (DO_NOT_TRACK)' },
    { label: 'Model pricing catalog', ok: caps.pricing_models > 0, detail: `${caps.pricing_models} models` },
  ];
  return (
    <SettingsGroup title="Setup Checklist">
      {checks.map((item) => (
        <SettingsRow
          key={item.label}
          label={item.label}
          control={
            <Badge variant={item.ok ? 'success' : 'warning'}>{item.detail}</Badge>
          }
        />
      ))}
    </SettingsGroup>
  );
}
