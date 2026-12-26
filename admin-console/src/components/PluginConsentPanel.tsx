import { useState } from 'react';
import { useMutation } from '@tanstack/react-query';
import { checkPluginConsent, grantPluginConsent } from '~/api/ops_extras';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { emitToast } from '~/components/ToastHost';

export function PluginConsentPanel() {
  const [pluginId, setPluginId] = useState('');
  const [version, setVersion] = useState('');
  const [status, setStatus] = useState<null | { id: string; version: string; allowed: boolean }>(null);
  const [error, setError] = useState<string | null>(null);

  const checkMut = useMutation({
    mutationFn: () => checkPluginConsent(pluginId.trim(), version.trim()),
    onSuccess: (res) => {
      setError(null);
      setStatus({ id: pluginId.trim(), version: version.trim(), allowed: res.allowed });
    },
    onError: (e: unknown) => {
      const msg = e instanceof Error ? e.message : String(e);
      setError(msg);
      setStatus(null);
    },
  });

  const grantMut = useMutation({
    mutationFn: () => grantPluginConsent(pluginId.trim(), version.trim()),
    onSuccess: (res) => {
      setError(null);
      setStatus({ id: pluginId.trim(), version: version.trim(), allowed: res.allowed });
      emitToast(`Granted consent for ${pluginId.trim()}@${version.trim()}`, 'success');
    },
    onError: (e: unknown) => {
      const msg = e instanceof Error ? e.message : String(e);
      setError(msg);
      emitToast(msg, 'error');
    },
  });

  const valid = pluginId.trim() !== '' && version.trim() !== '';

  return (
    <section className="max-w-[720px] rounded-xl border border-border bg-card p-4 space-y-3">
      <div>
        <h3 className="text-[15px] font-semibold">Plugin Consent</h3>
        <p className="text-xs text-muted-foreground">
          Check or grant activation consent for a plugin version (/api/v1/plugins/consent/:id/:version).
        </p>
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <Input
          aria-label="Plugin ID"
          placeholder="plugin-id"
          value={pluginId}
          onChange={(e) => setPluginId(e.target.value)}
          className="h-8 w-44 text-xs font-mono"
        />
        <Input
          aria-label="Plugin version"
          placeholder="1.0.0"
          value={version}
          onChange={(e) => setVersion(e.target.value)}
          className="h-8 w-28 text-xs font-mono"
        />
        <Button size="sm" variant="outline" disabled={!valid || checkMut.isPending} onClick={() => checkMut.mutate()}>
          Check
        </Button>
        <Button size="sm" disabled={!valid || grantMut.isPending} onClick={() => grantMut.mutate()}>
          Grant consent
        </Button>
      </div>
      {error ? (
        <p role="alert" className="text-xs text-destructive">
          {error}
        </p>
      ) : null}
      {status ? (
        <div className="flex items-center gap-2 text-xs">
          <code className="font-mono">
            {status.id}@{status.version}
          </code>
          <Badge variant={status.allowed ? 'success' : 'warning'}>
            {status.allowed ? 'allowed' : 'not consented'}
          </Badge>
        </div>
      ) : null}
    </section>
  );
}
