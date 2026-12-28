import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { createChatConnector, listChatConnectors } from '~/api/paperclip_waves';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { Label } from '~/components/ui/label';
import { emitToast } from '~/components/ToastHost';

/**
 * Paperclip Wave 10 #20: Chat Connectors (Telegram / Discord / Email).
 */
export function ChatConnectorsPanel() {
  const qc = useQueryClient();
  const [provider, setProvider] = useState<'telegram' | 'discord' | 'email'>('telegram');
  const [channelId, setChannelId] = useState('');
  const [factoryId, setFactoryId] = useState('');
  const [allowGates, setAllowGates] = useState(false);

  const listQuery = useQuery({
    queryKey: ['chat-connectors'],
    queryFn: listChatConnectors,
    retry: false,
  });

  const createMut = useMutation({
    mutationFn: () =>
      createChatConnector({
        provider,
        external_channel_id: channelId.trim(),
        factory_id: factoryId.trim() || undefined,
        allow_gate_decisions: allowGates,
      }),
    onSuccess: (res) => {
      setChannelId('');
      setFactoryId('');
      setAllowGates(false);
      void qc.invalidateQueries({ queryKey: ['chat-connectors'] });
      emitToast(`Đã kết nối ${res.binding.provider} (${res.binding.external_channel_id}).`, 'success');
    },
    onError: (err) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const bindings = listQuery.data?.bindings ?? [];

  return (
    <section
      className="rounded-md border border-border bg-muted/10 p-4 space-y-4"
      data-testid="chat-connectors-panel"
    >
      <div className="flex items-center justify-between gap-2">
        <div>
          <h2 className="text-sm font-semibold">Chat Connectors — Telegram / Discord / Email (#20)</h2>
          <p className="text-xs text-muted-foreground">
            Liên kết kênh chat ngoài với Factory để nhận cảnh báo và duyệt cổng phê duyệt từ xa.
          </p>
        </div>
        <Button size="sm" variant="outline" onClick={() => void listQuery.refetch()}>
          Làm mới
        </Button>
      </div>

      <form
        className="grid grid-cols-1 md:grid-cols-4 gap-2 items-end"
        onSubmit={(e) => {
          e.preventDefault();
          if (!channelId.trim()) return;
          createMut.mutate();
        }}
      >
        <div className="space-y-1">
          <Label htmlFor="conn-provider" className="text-xs">
            Provider
          </Label>
          <select
            id="conn-provider"
            value={provider}
            onChange={(e) =>
              setProvider(e.target.value as 'telegram' | 'discord' | 'email')
            }
            className="flex h-9 w-full rounded-md border border-border bg-background px-2 text-xs"
          >
            <option value="telegram">telegram</option>
            <option value="discord">discord</option>
            <option value="email">email</option>
          </select>
        </div>
        <div className="space-y-1">
          <Label htmlFor="conn-channel" className="text-xs">
            External Channel / Chat ID
          </Label>
          <Input
            id="conn-channel"
            className="h-9 text-xs"
            placeholder="VD: -100123456789"
            value={channelId}
            onChange={(e) => setChannelId(e.target.value)}
          />
        </div>
        <div className="space-y-1">
          <Label htmlFor="conn-factory" className="text-xs">
            Factory ID (tùy chọn)
          </Label>
          <Input
            id="conn-factory"
            className="h-9 text-xs"
            placeholder="fac_..."
            value={factoryId}
            onChange={(e) => setFactoryId(e.target.value)}
          />
        </div>
        <div className="flex items-center gap-2">
          <label className="flex items-center gap-1.5 text-xs">
            <input
              type="checkbox"
              checked={allowGates}
              onChange={(e) => setAllowGates(e.target.checked)}
            />
            Duyệt gate
          </label>
          <Button type="submit" size="sm" disabled={!channelId.trim() || createMut.isPending}>
            Thêm kết nối
          </Button>
        </div>
      </form>

      {bindings.length === 0 ? (
        <p className="text-xs text-muted-foreground">Chưa có Chat Connector nào được cấu hình.</p>
      ) : (
        <div className="space-y-1.5">
          {bindings.map((b) => (
            <div
              key={b.id}
              className="flex items-center justify-between gap-2 rounded border border-border bg-background px-3 py-2 text-xs"
            >
              <div className="flex items-center gap-2 flex-wrap">
                <Badge variant="secondary">{b.provider}</Badge>
                <span className="font-mono">{b.external_channel_id}</span>
                {b.factory_id ? (
                  <span className="text-muted-foreground font-mono">→ {b.factory_id}</span>
                ) : null}
              </div>
              <div className="flex items-center gap-1.5">
                {b.allow_gate_decisions ? (
                  <Badge variant="warning">Gate decisions</Badge>
                ) : null}
                <Badge variant={b.enabled ? 'success' : 'outline'}>
                  {b.enabled ? 'enabled' : 'disabled'}
                </Badge>
              </div>
            </div>
          ))}
        </div>
      )}
    </section>
  );
}
