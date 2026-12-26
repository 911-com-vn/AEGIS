import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  listNodeRevocations,
  reloadNodeCRL,
  revokeNodeCert,
  unrevokeNodeCert,
  type NodeCertRevocation,
} from '~/api/nodes';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { Label } from '~/components/ui/label';
import { ConfirmDialog } from '~/components/ConfirmDialog';
import { emitToast } from '~/components/ToastHost';

export function NodeCertRevocationsPanel({ prefillNodeId }: { prefillNodeId?: string }) {
  const qc = useQueryClient();
  const revQuery = useQuery({
    queryKey: ['node-revocations'],
    queryFn: listNodeRevocations,
    staleTime: 15_000,
    retry: false,
  });

  const [serial, setSerial] = useState('');
  const [nodeId, setNodeId] = useState(prefillNodeId ?? '');
  const [reason, setReason] = useState('');
  const [formError, setFormError] = useState<string | null>(null);
  const [removeTarget, setRemoveTarget] = useState<NodeCertRevocation | null>(null);

  useEffect(() => {
    if (prefillNodeId) setNodeId(prefillNodeId);
  }, [prefillNodeId]);

  const revokeMut = useMutation({
    mutationFn: () =>
      revokeNodeCert({
        serial: serial.trim(),
        node_id: nodeId.trim() || undefined,
        reason: reason.trim() || undefined,
      }),
    onSuccess: (rec) => {
      setSerial('');
      setReason('');
      setFormError(null);
      void qc.invalidateQueries({ queryKey: ['node-revocations'] });
      void qc.invalidateQueries({ queryKey: ['nodes'] });
      emitToast(`Revoked cert ${rec.serial_hex}`, 'success');
    },
    onError: (e: unknown) => {
      setFormError(e instanceof Error ? e.message : String(e));
    },
  });

  const removeMut = useMutation({
    mutationFn: (s: string) => unrevokeNodeCert(s),
    onSuccess: (res) => {
      setRemoveTarget(null);
      void qc.invalidateQueries({ queryKey: ['node-revocations'] });
      emitToast(`Removed revocation ${res.serial_hex}`, 'success');
    },
    onError: (e: unknown) => {
      setRemoveTarget(null);
      emitToast(e instanceof Error ? e.message : String(e), 'error');
    },
  });

  const reloadMut = useMutation({
    mutationFn: reloadNodeCRL,
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: ['node-revocations'] });
      emitToast(`CRL reloaded (${res.crl.count} serial(s))`, 'success');
    },
    onError: (e: unknown) => {
      emitToast(e instanceof Error ? e.message : String(e), 'error');
    },
  });

  const crl = revQuery.data?.crl;
  const adminItems = revQuery.data?.items ?? [];

  return (
    <section
      id="node-cert-revocations"
      className="mt-6 rounded-xl border border-border bg-card p-4 space-y-4"
    >
      <div className="flex items-center justify-between gap-2 flex-wrap">
        <div>
          <h2 className="text-base font-semibold">Node Certificate Revocations</h2>
          <p className="text-xs text-muted-foreground">
            Revoke individual mTLS node certificates by serial (hex or decimal), supplementing AEGIS_TLS_CLIENT_CRL_FILE.
          </p>
        </div>
        <div className="flex items-center gap-2 flex-wrap">
          <Badge variant={crl?.configured ? 'success' : 'outline'}>
            CRL: {crl?.configured ? `${crl.count} revoked` : 'not configured'}
          </Badge>
          {crl?.configured ? (
            <Button
              type="button"
              size="sm"
              variant="outline"
              disabled={reloadMut.isPending}
              onClick={() => reloadMut.mutate()}
            >
              {reloadMut.isPending ? 'Reloading…' : 'Reload CRL'}
            </Button>
          ) : null}
        </div>
      </div>

      <form
        className="grid grid-cols-1 md:grid-cols-4 gap-2 items-end"
        onSubmit={(e) => {
          e.preventDefault();
          if (!serial.trim()) {
            setFormError('Certificate serial is required.');
            return;
          }
          revokeMut.mutate();
        }}
      >
        <div className="space-y-1">
          <Label htmlFor="revoke-serial" className="text-xs">Serial (hex / dec) *</Label>
          <Input
            id="revoke-serial"
            value={serial}
            onChange={(e) => setSerial(e.target.value)}
            placeholder="0x1A:2B:3C"
            className="font-mono text-xs"
          />
        </div>
        <div className="space-y-1">
          <Label htmlFor="revoke-node-id" className="text-xs">Node ID (optional, sets offline)</Label>
          <Input
            id="revoke-node-id"
            value={nodeId}
            onChange={(e) => setNodeId(e.target.value)}
            placeholder="node_claude_01"
            className="font-mono text-xs"
          />
        </div>
        <div className="space-y-1">
          <Label htmlFor="revoke-reason" className="text-xs">Reason</Label>
          <Input
            id="revoke-reason"
            value={reason}
            onChange={(e) => setReason(e.target.value)}
            placeholder="Key rotation / host retired"
            className="text-xs"
          />
        </div>
        <Button type="submit" size="sm" variant="destructive" disabled={revokeMut.isPending}>
          {revokeMut.isPending ? 'Revoking…' : 'Revoke certificate'}
        </Button>
      </form>

      {formError ? (
        <p role="alert" className="text-xs text-destructive">{formError}</p>
      ) : null}

      {revQuery.error ? (
        <p className="text-xs text-muted-foreground">
          Revocations unavailable ({revQuery.error instanceof Error ? revQuery.error.message : 'error'}).
        </p>
      ) : adminItems.length === 0 && (crl?.serials?.length ?? 0) === 0 ? (
        <p className="text-xs text-muted-foreground">No revoked node certificates recorded.</p>
      ) : (
        <div className="rounded-md border border-border overflow-x-auto">
          <table className="w-full text-xs">
            <thead className="bg-muted/50 text-left">
              <tr>
                <th className="px-2 py-1.5">Source</th>
                <th className="px-2 py-1.5">Serial (hex)</th>
                <th className="px-2 py-1.5">Node</th>
                <th className="px-2 py-1.5">Reason</th>
                <th className="px-2 py-1.5">By / At</th>
                <th className="px-2 py-1.5 text-right">Actions</th>
              </tr>
            </thead>
            <tbody>
              {(crl?.serials ?? []).map((s) => (
                <tr key={`crl-${s}`} className="border-t">
                  <td className="px-2 py-1.5"><Badge variant="outline">crl</Badge></td>
                  <td className="px-2 py-1.5 font-mono">{s}</td>
                  <td className="px-2 py-1.5 text-muted-foreground">—</td>
                  <td className="px-2 py-1.5 text-muted-foreground">CA-signed CRL</td>
                  <td className="px-2 py-1.5 text-muted-foreground">
                    {crl?.last_checked_at ? new Date(crl.last_checked_at).toLocaleString() : '—'}
                  </td>
                  <td className="px-2 py-1.5 text-right text-muted-foreground">—</td>
                </tr>
              ))}
              {adminItems.map((it) => (
                <tr key={`adm-${it.serial_dec}`} className="border-t">
                  <td className="px-2 py-1.5"><Badge variant="secondary">admin</Badge></td>
                  <td className="px-2 py-1.5 font-mono">{it.serial_hex}</td>
                  <td className="px-2 py-1.5 font-mono">{it.node_id || '—'}</td>
                  <td className="px-2 py-1.5">{it.reason || '—'}</td>
                  <td className="px-2 py-1.5 text-muted-foreground">
                    {it.revoked_by} · {new Date(it.revoked_at).toLocaleString()}
                  </td>
                  <td className="px-2 py-1.5 text-right">
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      disabled={removeMut.isPending}
                      onClick={() => setRemoveTarget(it)}
                    >
                      Remove
                    </Button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <ConfirmDialog
        open={removeTarget !== null}
        title="Remove certificate revocation?"
        description={
          removeTarget
            ? `Allow certificate serial ${removeTarget.serial_hex} to connect again?`
            : ''
        }
        confirmLabel="Remove"
        cancelLabel="Cancel"
        onCancel={() => setRemoveTarget(null)}
        onConfirm={() => {
          if (removeTarget) removeMut.mutate(removeTarget.serial_dec);
        }}
      />
    </section>
  );
}
