import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { getPolicyConfig, savePolicyConfig } from '~/api/knowledge';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { ConfirmDialog } from '~/components/ConfirmDialog';
import { emitToast } from '~/components/ToastHost';

export function PolicyConfigPanel() {
  const qc = useQueryClient();
  const [kind, setKind] = useState<'interceptors' | 'routing'>('interceptors');
  const [draft, setDraft] = useState('');
  const [confirmSave, setConfirmSave] = useState(false);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  const query = useQuery({
    queryKey: ['system-policy-config', kind],
    queryFn: () => getPolicyConfig(kind),
    staleTime: 15_000,
    retry: false,
  });

  useEffect(() => {
    if (query.data) {
      setDraft(query.data.content);
      setErrorMsg(null);
    }
  }, [query.data]);

  const saveMut = useMutation({
    mutationFn: () => savePolicyConfig(kind, draft),
    onSuccess: (res) => {
      setConfirmSave(false);
      setErrorMsg(null);
      void qc.invalidateQueries({ queryKey: ['system-policy-config', kind] });
      emitToast(`Saved ${res.path}`, 'success');
    },
    onError: (e: unknown) => {
      setConfirmSave(false);
      setErrorMsg(e instanceof Error ? e.message : String(e));
    },
  });

  const writeEnabled = Boolean(query.data?.write_enabled);

  return (
    <section className="max-w-[720px] rounded-xl border border-border bg-card p-4 space-y-3">
      <div className="flex items-center justify-between gap-2 flex-wrap">
        <div>
          <h3 className="text-[15px] font-semibold">Policy Config Files (F7 / F5)</h3>
          <p className="text-xs text-muted-foreground">
            Inspect and validate <code>aegis_interceptors.yaml</code> and <code>aegis_routing.yaml</code>.
          </p>
        </div>
        <div className="flex items-center gap-1.5">
          <Button
            type="button"
            size="sm"
            variant={kind === 'interceptors' ? 'default' : 'outline'}
            onClick={() => setKind('interceptors')}
          >
            Interceptors (F7)
          </Button>
          <Button
            type="button"
            size="sm"
            variant={kind === 'routing' ? 'default' : 'outline'}
            onClick={() => setKind('routing')}
          >
            Routing (F5)
          </Button>
        </div>
      </div>

      <div className="flex items-center gap-2 text-xs flex-wrap">
        <Badge variant={query.data?.exists ? 'success' : 'warning'}>
          {query.data?.exists ? 'loaded' : 'file missing'}
        </Badge>
        <Badge variant={writeEnabled ? 'secondary' : 'outline'}>
          {writeEnabled ? 'editable' : 'read-only'}
        </Badge>
        {query.data?.path ? <code className="text-muted-foreground">{query.data.path}</code> : null}
      </div>

      <textarea
        aria-label={`Policy YAML ${kind}`}
        rows={8}
        readOnly={!writeEnabled}
        value={draft}
        onChange={(e) => setDraft(e.target.value)}
        placeholder={query.data?.exists ? '' : 'File not present on disk.'}
        className="w-full rounded-md border border-border bg-background p-2 font-mono text-xs"
      />

      {errorMsg ? (
        <p role="alert" className="text-xs text-destructive">{errorMsg}</p>
      ) : null}

      <div className="flex items-center gap-2">
        <Button type="button" size="sm" variant="outline" onClick={() => void query.refetch()}>
          Reload
        </Button>
        {writeEnabled ? (
          <Button
            type="button"
            size="sm"
            disabled={saveMut.isPending}
            onClick={() => setConfirmSave(true)}
          >
            Validate &amp; Save
          </Button>
        ) : (
          <span className="text-xs text-muted-foreground">
            Set <code>AEGIS_CONFIG_WRITE_ENABLED=1</code> on gateway to enable saving.
          </span>
        )}
      </div>

      <ConfirmDialog
        open={confirmSave}
        title={`Save ${kind} YAML?`}
        description="The gateway validates YAML schema before atomically writing the file and records an audit event."
        confirmLabel="Save"
        cancelLabel="Cancel"
        onCancel={() => setConfirmSave(false)}
        onConfirm={() => saveMut.mutate()}
      />
    </section>
  );
}
