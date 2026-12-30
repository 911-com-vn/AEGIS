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
import { useLocale } from '~/hooks/useLocale';
import { t } from '~/i18n/messages';

export default function AgentChat() {
  const locale = useLocale();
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
      if (!activeFactory) throw new Error(t(locale, 'chat.error.no_factory'));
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
      emitToast(t(locale, 'chat.toast.created'), 'default');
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
      emitToast(`${t(locale, 'chat.toast.handed_off_prefix')} ${res.work_item_id}.`, 'default');
    },
    onError: (err: Error) => emitToast(`${t(locale, 'chat.toast.handoff_failed')}: ${err.message}`, 'error'),
  });

  const activeThread = messagesQ.data?.thread ?? threads.find((thread) => thread.id === activeThreadId) ?? null;
  const messages = messagesQ.data?.messages ?? [];

  return (
    <div className="space-y-4">
      <div className="flex items-center justify-between gap-3 flex-wrap">
        <div>
          <h1 className="text-xl font-semibold">{t(locale, 'chat.title')}</h1>
          <p className="text-sm text-muted-foreground">
            {t(locale, 'chat.subtitle')}
          </p>
        </div>
        <div className="flex items-center gap-2">
          <label htmlFor="chat-factory-select" className="text-xs text-muted-foreground">
            {t(locale, 'chat.label.factory')}:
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
            {factories.length === 0 ? <option value="">{t(locale, 'chat.factory.empty')}</option> : null}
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
            <CardTitle className="text-base">{t(locale, 'chat.threads.title')} ({threads.length})</CardTitle>
            <CardDescription>{t(locale, 'chat.threads.desc')}</CardDescription>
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
                aria-label={t(locale, 'chat.input.new_title')}
                placeholder={t(locale, 'chat.input.new_title')}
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
                  placeholder={t(locale, 'chat.input.worker')}
                  value={newWorker}
                  onChange={(e) => setNewWorker(e.target.value)}
                />
                <Button
                  type="submit"
                  size="sm"
                  disabled={!activeFactoryId || !newTitle.trim() || createThreadMut.isPending}
                >
                  {t(locale, 'chat.action.create_thread')}
                </Button>
              </div>
            </form>

            <div className="divide-y divide-border rounded-md border border-border">
              {threads.length === 0 ? (
                <p className="p-3 text-xs text-muted-foreground">{t(locale, 'chat.threads.empty')}</p>
              ) : (
                threads.map((thread) => (
                  <button
                    key={thread.id}
                    type="button"
                    onClick={() => setSelectedThreadId(thread.id)}
                    className={`w-full text-left px-3 py-2.5 text-sm hover:bg-muted/50 transition-colors duration-150 flex items-center justify-between gap-2 ${
                      thread.id === activeThreadId ? 'bg-muted font-medium' : ''
                    }`}
                  >
                    <div className="min-w-0">
                      <div className="truncate">{thread.title}</div>
                      <div className="text-xs text-muted-foreground font-mono">
                        @{thread.worker_name} • {thread.id}
                      </div>
                    </div>
                    <Badge
                      variant={thread.linked_work_item_id ? 'default' : 'outline'}
                      className="whitespace-nowrap shrink-0"
                    >
                      {thread.linked_work_item_id ? t(locale, 'chat.status.handed_off') : thread.status}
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
                {activeThread ? activeThread.title : t(locale, 'chat.thread.select_prompt')}
              </CardTitle>
              {activeThread ? (
                <CardDescription className="font-mono text-xs">
                  {activeThread.id} • @{activeThread.worker_name}
                  {activeThread.linked_work_item_id ? (
                    <>
                      {' '}• {t(locale, 'chat.label.work_item')}:{' '}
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
                {handoffMut.isPending ? t(locale, 'chat.action.handing_off') : t(locale, 'chat.action.handoff')}
              </Button>
            ) : null}
          </CardHeader>

          <CardContent className="flex-1 flex flex-col justify-between gap-3 pt-4">
            <div className="space-y-2.5 max-h-[340px] overflow-y-auto pr-1">
              {threadsQ.isError || messagesQ.isError ? (
                <p className="text-sm text-destructive">
                  {t(locale, 'chat.error.load')}: {((messagesQ.error ?? threadsQ.error) as Error)?.message}
                </p>
              ) : null}
              {!activeThread ? (
                <p className="text-sm text-muted-foreground">{t(locale, 'chat.empty.no_thread')}</p>
              ) : messages.length === 0 ? (
                <p className="text-sm text-muted-foreground">{t(locale, 'chat.empty.no_messages')}</p>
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
                        <div className="text-xs opacity-80 mb-0.5 font-mono">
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
                    {t(locale, 'chat.waiting.prefix')} @{activeThread.worker_name} {t(locale, 'chat.waiting.suffix')}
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
                  placeholder={t(locale, 'chat.input.message_placeholder')}
                  value={draft}
                  onChange={(e) => setDraft(e.target.value)}
                />
                <Button type="submit" disabled={!draft.trim() || sendMsgMut.isPending}>
                  {t(locale, 'chat.action.send')}
                </Button>
              </form>
            ) : null}
          </CardContent>
        </Card>
      </div>
    </div>
  );
}
