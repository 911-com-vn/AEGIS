import { Badge } from '~/components/ui/badge';
import { SettingsGroup, SettingsRow } from '~/components/SettingsGroup';
import type { ModelPricingResponse } from '~/api/system';

/**
 * F17-Δ22 #489: Tier summary panel for model quotas/pricing.
 */
export function AgentUsagePanel({ pricing }: { pricing?: ModelPricingResponse }) {
  if (!pricing) return null;
  const counts: Record<string, number> = { background: 0, standard: 0, frontier: 0 };
  for (const entry of Object.values(pricing.models)) {
    counts[entry.tier] = (counts[entry.tier] ?? 0) + 1;
  }
  return (
    <SettingsGroup title="Usage Tier Breakdown">
      <SettingsRow
        label="Background tier"
        help="Low-cost models for summaries and automation"
        control={<Badge variant="success">{counts.background} models</Badge>}
      />
      <SettingsRow
        label="Standard tier"
        help="Balanced daily coding and review models"
        control={<Badge variant="secondary">{counts.standard} models</Badge>}
      />
      <SettingsRow
        label="Frontier tier"
        help="High-reasoning models gated by budget policy"
        control={<Badge variant="warning">{counts.frontier} models</Badge>}
      />
    </SettingsGroup>
  );
}
