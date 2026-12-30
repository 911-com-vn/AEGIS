import { useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { listFactories } from '~/api/factories';
import {
  createFactoryChat,
  handoffChatToWorkItem,
  listChatMessages,
  listFactoryChats,
  postChatMessage,
} from '~/api/collab';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '~/components/ui/card';
import { Input } from '~/components/ui/input';
import { Label } from '~/components/ui/label';
import { emitToast } from '~/components/ToastHost';

export default function AgentChat() {
  const qc = useQueryClient();
  const [factoryId, setFactoryId] = useState('');
  const [selectedThreadId, setSelectedThreadId] = useState<string | null>(null);
  const [newTitle, setNewTitle] = useState('');
  const [newWorker, setNewWorker] = useState('foreman');
  const [draft, setDraft] = useState('');
  const [pendingRunId, setPendingRunId] = useState<string | null>(null);

  const factoriesQ = useQuery({
    queryKey: ['factories', 'chat-picker'],
    queryFn: () => listFactories(),
    staleTime: 15_000,
  });

  const factories = factoriesQ.data?.items ?? [];
  const activeFactory = factories.find((f) => f.id === factoryId) ?? factories[0] ?? null;
  const activeFactoryId = activeFactory?.id ?? '';

  useEffect(() => {
    if (!factoryId && factories.length > 0) {
      setFactoryId(factories[0].id);
    }
  }, [factoryId, factories]);

  const threadsQ = useQuery({
    queryKey: ['agent-chats', activeFactoryId],
    queryFn: () => listFactoryChats(activeFactoryId),
    enabled: Boolean(activeFactoryId),
  });

  const threads = threadsQ.data?.threads ?? [];
  const activeThreadId = selectedThreadId ?? threads[0]?.id ?? null;

  const messagesQ = useQuery({
    queryKey: ['agent-chat-messages', activeThreadId],
    queryFn: () => listChatMessages(activeThreadId!),
    enabled: Boolean(activeThreadId),
    refetchInterval: (query) => {
      const msgs = query.state.data?.messages ?? [];
      const last = msgs[msgs.length - 1];
      if (pendingRunId || (last && last.author_kind === 'human')) return 2000;
      return false;
    },
  });

  useEffect(() => {
    const msgs = messagesQ.data?.messages ?? [];
    const last = msgs[msgs.length - 1];
    if (pendingRunId && last && last.author_kind === 'agent') {
      setPendingRunId(null);
    }
  }, [messagesQ.data?.messages, pendingRunId]);

  const createThreadMut = useMutation({
    mutationFn: () => {
      if (!activeFactory) throw new Error('Chưa chọn Factory');
      return createFactoryChat(activeFactory.id, {
        workspace_id: activeFactory.workspace_id,
        worker_name: newWorker.trim() || 'foreman',
        title: newTitle.trim(),
      });
    },
    onSuccess: (res) => {
      setNewTitle('');
      setSelectedThreadId(res.thread.id);
      void qc.invalidateQueries({ queryKey: ['agent-chats', activeFactoryId] });
      emitToast('Đã tạo hội thoại Agent Chat mới.', 'default');
    },
    onError: (err: Error) => emitToast(err.message, 'error'),
  });

  const sendMsgMut = useMutation({
    mutationFn: () => postChatMessage(activeThreadId!, draft.trim()),
    onSuccess: (res) => {
      setDraft('');
      if (res.reply_pending && res.reply_run_id) {
        setPendingRunId(res.reply_run_id);
      } else {
        setPendingRunId(null);
      }
      void qc.invalidateQueries({ queryKey: ['agent-chat-messages', activeThreadId] });
      void qc.invalidateQueries({ queryKey: ['agent-chats', activeFactoryId] });
    },
    onError: (err: Error) => emitToast(err.message, 'error'),
  });

  const handoffMut = useMutation({
    mutationFn: () => handoffChatToWorkItem(activeThreadId!),
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: ['agent-chat-messages', activeThreadId] });
      void qc.invalidateQueries({ queryKey: ['agent-chats', activeFactoryId] });
      emitToast(`Đã chuyển giao thành Work Item ${res.work_item_id}.`, 'default');
    },
    onError: (err: Error) => emitToast(`Chuyển giao thất bại: ${err.message}`, 'error'),
  });

  const activeThread = messagesQ.data?.thread ?? threads.find((t) => t.id === activeThreadId) ?? null;
  const messages = messagesQ.data?.messages ?? [];

  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between gap-3 flex-wrap">
        <div>
          <h1 className="text-xl font-semibold">Agent Chat</h1>
          <p className="text-sm text-muted-foreground">
            Trao đổi trực tiếp 1-1 với Foreman / Worker và chuyển giao sang Work Item khi đã chốt phạm vi.
          </p>
        </div>
        <div className="flex items-center gap-2">
          <label htmlFor="chat-factory-select" className="text-xs text-muted-foreground">
            Factory:
          </label>
          <select
            id="chat-factory-select"
            className="h-9 rounded-md border border-input bg-background px-3 text-sm"
            value={activeFactoryId}
            onChange={(e) => {
              setFactoryId(e.target.value);
              setSelectedThreadId(null);
            }}
          >
            {factories.length === 0 ? <option value="">Chưa có Factory</option> : null}
            {factories.map((f) => (
              <option key={f.id} value={f.id}>
                {f.name} ({f.workspace_id})
              </option>
            ))}
          </select>
        </div>
      </div>

      <div className="grid grid-cols-1 lg:grid-cols-12 gap-4">
        <Card className="lg:col-span-4">
          <CardHeader className="pb-3">
            <CardTitle className="text-base">Hội thoại ({threads.length})</CardTitle>
            <CardDescription>Tạo luồng chat mới hoặc chọn luồng đang mở.</CardDescription>
          </CardHeader>
          <CardContent className="space-y-3">
            <form
              className="space-y-2"
              onSubmit={(e) => {
                e.preventDefault();
                if (newTitle.trim()) createThreadMut.mutate();
              }}
            >
              <Label htmlFor="chat-new-title" className="sr-only">
                Tiêu đề hội thoại mới
              </Label>
              <Input
                id="chat-new-title"
                aria-label="Tiêu đề hội thoại mới"
                placeholder="Tiêu đề hội thoại mới…"
                value={newTitle}
                onChange={(e) => setNewTitle(e.target.value)}
              />
              <div className="flex gap-2">
                <Label htmlFor="chat-new-worker" className="sr-only">
                  Worker phụ trách
                </Label>
                <Input
                  id="chat-new-worker"
                  aria-label="Worker phụ trách"
                  className="max-w-[140px]"
                  placeholder="worker (foreman)"
                  value={newWorker}
                  onChange={(e) => setNewWorker(e.target.value)}
                />
                <Button
                  type="submit"
                  size="sm"
                  disabled={!activeFactoryId || !newTitle.trim() || createThreadMut.isPending}
                >
                  Tạo hội thoại
                </Button>
              </div>
            </form>

            <div className="divide-y divide-border rounded-md border border-border">
              {threads.length === 0 ? (
                <p className="p-3 text-xs text-muted-foreground">Chưa có hội thoại nào cho Factory này.</p>
              ) : (
                threads.map((t) => (
                  <button
                    key={t.id}
                    type="button"
                    onClick={() => setSelectedThreadId(t.id)}
                    className={`w-full text-left px-3 py-2.5 text-sm hover:bg-muted/50 flex items-center justify-between gap-2 ${
                      t.id === activeThreadId ? 'bg-muted font-medium' : ''
                    }`}
                  >
                    <div className="min-w-0">
                      <div className="truncate">{t.title}</div>
                      <div className="text-[11px] text-muted-foreground font-mono">
                        @{t.worker_name} • {t.id}
                      </div>
                    </div>
                    <Badge variant={t.linked_work_item_id ? 'default' : 'outline'}>
                      {t.linked_work_item_id ? 'Handed off' : t.status}
                    </Badge>
                  </button>
                ))
              )}
            </div>
          </CardContent>
        </Card>

        <Card className="lg:col-span-8 flex flex-col min-h-[460px]">
          <CardHeader className="pb-3 border-b border-border flex flex-row items-center justify-between gap-2 flex-wrap">
            <div>
              <CardTitle className="text-base">
                {activeThread ? activeThread.title : 'Chọn một hội thoại'}
              </CardTitle>
              {activeThread ? (
                <CardDescription className="font-mono text-xs">
                  {activeThread.id} • @{activeThread.worker_name}
                  {activeThread.linked_work_item_id ? (
                    <>
                      {' '}• Work Item:{' '}
                      <Link className="underline text-primary" to={`/admin/factories/${activeThread.factory_id}`}>
                        {activeThread.linked_work_item_id}
                      </Link>
                    </>
                  ) : null}
                </CardDescription>
              ) : null}
            </div>
            {activeThread && !activeThread.linked_work_item_id ? (
              <Button
                type="button"
                size="sm"
                disabled={handoffMut.isPending}
                onClick={() => handoffMut.mutate()}
              >
                {handoffMut.isPending ? 'Đang chuyển giao…' : 'Tạo Work Item từ hội thoại'}
              </Button>
            ) : null}
          </CardHeader>

          <CardContent className="flex-1 flex flex-col justify-between gap-3 pt-4">
            <div className="space-y-2.5 max-h-[340px] overflow-y-auto pr-1">
              {threadsQ.isError || messagesQ.isError ? (
                <p className="text-sm text-destructive">
                  Lỗi tải dữ liệu Agent Chat: {((messagesQ.error ?? threadsQ.error) as Error)?.message}
                </p>
              ) : null}
              {!activeThread ? (
                <p className="text-sm text-muted-foreground">Chọn hoặc tạo một hội thoại bên trái để bắt đầu.</p>
              ) : messages.length === 0 ? (
                <p className="text-sm text-muted-foreground">Chưa có tin nhắn nào. Hãy nhập yêu cầu đầu tiên bên dưới.</p>
              ) : (
                messages.map((m) => {
                  const isHuman = m.author_kind === 'human';
                  return (
                    <div
                      key={m.id}
                      className={`flex ${isHuman ? 'justify-end' : 'justify-start'}`}
                    >
                      <div
                        className={`max-w-[80%] rounded-xl px-3.5 py-2 text-sm whitespace-pre-wrap ${
                          isHuman
                            ? 'bg-primary text-primary-foreground'
                            : 'bg-muted text-foreground border border-border'
                        }`}
                      >
                        <div className="text-[10px] opacity-80 mb-0.5 font-mono">
                          {m.author_id} ({m.author_kind}){m.run_id ? ` • ${m.run_id}` : ''}
                        </div>
                        {m.body}
                      </div>
                    </div>
                  );
                })
              )}
              {activeThread && (pendingRunId || (messages.length > 0 && messages[messages.length - 1].author_kind === 'human')) ? (
                <div className="flex justify-start">
                  <div className="rounded-xl px-3.5 py-2 text-xs text-muted-foreground bg-muted/60 border border-dashed border-border">
                    Đang chờ @{activeThread.worker_name} phản hồi…
                    {pendingRunId ? (
                      <>
                        {' '}
                        <Link className="underline font-mono" to={`/admin/runs/${pendingRunId}`}>
                          {pendingRunId}
                        </Link>
                      </>
                    ) : null}
                  </div>
                </div>
              ) : null}
            </div>

            {activeThread ? (
              <form
                className="flex gap-2 items-end pt-2 border-t border-border"
                onSubmit={(e) => {
                  e.preventDefault();
                  if (draft.trim()) sendMsgMut.mutate();
                }}
              >
                <Label htmlFor="chat-message-composer" className="sr-only">
                  Tin nhắn gửi Foreman / Worker
                </Label>
                <textarea
                  id="chat-message-composer"
                  aria-label="Tin nhắn gửi Foreman / Worker"
                  rows={2}
                  className="flex-1 rounded-md border border-input bg-background px-3 py-2 text-sm"
                  placeholder="Nhập tin nhắn trao đổi với Foreman / Worker…"
                  value={draft}
                  onChange={(e) => setDraft(e.target.value)}
                />
                <Button type="submit" disabled={!draft.trim() || sendMsgMut.isPending}>
                  Gửi
                </Button>
              </form>
            ) : null}
          </CardContent>
        </Card>
      </div>
    </div>
  );
}
