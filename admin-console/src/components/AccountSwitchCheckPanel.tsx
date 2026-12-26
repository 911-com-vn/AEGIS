import { useState } from 'react';
import { useMutation } from '@tanstack/react-query';
import { checkAccountSwitch } from '~/api/principals';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { t, type Locale } from '~/i18n/messages';

export function AccountSwitchCheckPanel({ locale }: { locale: Locale }) {
  const [nextUserId, setNextUserId] = useState('');
  const [connectorId, setConnectorId] = useState('');
  const [ownerUserId, setOwnerUserId] = useState('');
  const [result, setResult] = useState<{ blocked: boolean; reason?: string } | null>(null);

  const check = useMutation({
    mutationFn: () =>
      checkAccountSwitch(
        nextUserId.trim(),
        connectorId.trim()
          ? [{ connector_id: connectorId.trim(), owner_user_id: ownerUserId.trim() }]
          : [],
      ),
    onSuccess: (res) => setResult(res),
    onError: (err: unknown) => {
      setResult({ blocked: true, reason: err instanceof Error ? err.message : String(err) });
    },
  });

  return (
    <details className="rounded-md border border-border bg-muted/20 p-3 text-xs">
      <summary className="cursor-pointer font-medium">
        {t(locale, 'principals.switch_check.title')}
      </summary>
      <div className="mt-3 grid grid-cols-1 sm:grid-cols-4 gap-2 items-end">
        <label className="space-y-1">
          <span className="text-muted-foreground">Next user ID</span>
          <Input
            value={nextUserId}
            onChange={(e) => setNextUserId(e.target.value)}
            placeholder="usr_bob"
            className="h-8 font-mono text-xs"
          />
        </label>
        <label className="space-y-1">
          <span className="text-muted-foreground">Connector ID (optional)</span>
          <Input
            value={connectorId}
            onChange={(e) => setConnectorId(e.target.value)}
            placeholder="conn_github_1"
            className="h-8 font-mono text-xs"
          />
        </label>
        <label className="space-y-1">
          <span className="text-muted-foreground">Owner user ID</span>
          <Input
            value={ownerUserId}
            onChange={(e) => setOwnerUserId(e.target.value)}
            placeholder="usr_alice"
            className="h-8 font-mono text-xs"
          />
        </label>
        <Button
          size="sm"
          disabled={!nextUserId.trim() || check.isPending}
          onClick={() => check.mutate()}
        >
          {t(locale, 'principals.switch_check.run')}
        </Button>
      </div>
      {result ? (
        <div
          className={`mt-2 rounded px-2.5 py-1.5 ${
            result.blocked
              ? 'border border-destructive/40 bg-destructive/10 text-destructive'
              : 'border border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300'
          }`}
        >
          {result.blocked ? `Blocked: ${result.reason ?? 'conflict'}` : 'Clear: safe to switch account.'}
        </div>
      ) : null}
    </details>
  );
}
