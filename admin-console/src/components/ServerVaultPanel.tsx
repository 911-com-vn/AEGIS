import { Badge } from '~/components/ui/badge';
import { SettingsGroup, SettingsRow } from '~/components/SettingsGroup';

/**
 * F17-Δ25 #496: Metadata-only secret status list (never renders secret values).
 */
export function ServerVaultPanel() {
  const keys = [
    { name: 'AEGIS_PG_DSN', scope: 'gateway', status: 'configured' },
    { name: 'AEGIS_REDIS_URL', scope: 'gateway', status: 'configured' },
    { name: 'ANTHROPIC_API_KEY / Claude auth', scope: 'node_claude_01', status: 'host-managed' },
    { name: 'Antigravity OAuth session', scope: 'node_agy_01', status: 'host-managed' },
    { name: 'OPENAI_API_KEY / Codex', scope: 'node_codex_01', status: 'quota-limited' },
  ];
  return (
    <SettingsGroup title="Secret Vault Status (metadata only)">
      {keys.map((k) => (
        <SettingsRow
          key={k.name}
          label={k.name}
          help={`Scope: ${k.scope}`}
          control={
            <Badge variant={k.status === 'quota-limited' ? 'warning' : 'outline'}>
              {k.status}
            </Badge>
          }
        />
      ))}
    </SettingsGroup>
  );
}
