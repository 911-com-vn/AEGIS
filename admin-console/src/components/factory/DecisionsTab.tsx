import { useState } from 'react';
import { useInfiniteQuery, useMutation, useQueryClient } from '@tanstack/react-query';
import { addDecision, listDecisions, type Decision, type DecisionThread, type MakerKind } from '~/api/decisions';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { emitToast } from '~/components/ToastHost';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';

const MAKER: Record<MakerKind, string> = { human: 'Người', agent: 'Agent', system: 'Hệ thống' };
const area = 'w-full rounded-md border border-border bg-background p-2 text-sm text-foreground';

function Entry({ entry, factoryId }: { entry: Decision; factoryId: string }) {
  // Links come from people and from GitHub; never follow another scheme.
  const url = entry.link.startsWith('https://') ? entry.link : undefined;
  const part = (label: string, text: string) =>
    text ? (
      <p className="whitespace-pre-wrap break-words text-sm text-muted-foreground">
        <span className="font-medium text-foreground">{label}:</span> {text}
      </p>
    ) : null;
  return (
    <div className="space-y-1">
      <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
        <Badge variant={entry.made_by_kind === 'human' ? 'default' : 'secondary'}>{MAKER[entry.made_by_kind]}</Badge>
        <span>{entry.made_by}</span>
        <span>{new Date(entry.created_at).toLocaleString('vi-VN')}</span>
        {entry.factory_id !== factoryId ? <span>{entry.factory_id || 'cả workspace'}</span> : null}
        {entry.work_item_id ? <code>{entry.work_item_id}</code> : null}
        {url ? (
          <a className="underline" href={url} target="_blank" rel="noopener noreferrer">
            Liên kết
          </a>
        ) : null}
      </div>
      <p className="whitespace-pre-wrap break-words text-sm font-medium text-foreground">{entry.decision}</p>
      {part('Lý do', entry.reasoning)}
      {part('Bối cảnh', entry.context)}
      {part('Kết quả', entry.outcome)}
    </div>
  );
}

function AddForm({ workspaceId, factoryId, about, onDone }: { workspaceId: string; factoryId: string; about?: number; onDone: () => void }) {
  const qc = useQueryClient();
  const [decision, setDecision] = useState('');
  const [reasoning, setReasoning] = useState('');
  const [outcome, setOutcome] = useState('');
  const add = useMutation({
    mutationFn: () => addDecision(workspaceId, { factory_id: factoryId, about, decision, reasoning, outcome }),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['decisions', workspaceId] });
      onDone();
    },
    onError: (err: Error) => emitToast(err.message),
  });
  const field = (label: string, value: string, set: (v: string) => void, max: number) => (
    <label className="block space-y-1 text-sm">
      <span className="font-medium text-foreground">{label}</span>
      <textarea className={area} rows={2} maxLength={max} value={value} onChange={(e) => set(e.target.value)} />
    </label>
  );
  return (
    <form
      className="space-y-2 rounded-lg border border-border p-3"
      onSubmit={(e) => {
        e.preventDefault();
        add.mutate();
      }}
    >
      {field(about ? 'Điều đã xảy ra hoặc đổi lại' : 'Quyết định', decision, setDecision, 1000)}
      {field('Lý do', reasoning, setReasoning, 4000)}
      {about ? field('Kết quả', outcome, setOutcome, 4000) : null}
      <p className="text-xs text-muted-foreground">Đã ghi thì không sửa hay xóa được. Agent có thể đọc mục này.</p>
      <div className="flex gap-2">
        <Button type="submit" size="sm" disabled={add.isPending || !decision.trim()}>
          Ghi lại
        </Button>
        <Button type="button" size="sm" variant="outline" onClick={onDone}>
          Bỏ
        </Button>
      </div>
    </form>
  );
}

function ThreadRow({ thread, workspaceId, factoryId }: { thread: DecisionThread; workspaceId: string; factoryId: string }) {
  const [adding, setAdding] = useState(false);
  return (
    <li className="space-y-3 rounded-lg border border-border p-3">
      <Entry entry={thread} factoryId={factoryId} />
      {thread.later.length > 0 ? (
        <ul aria-label="Về sau" className="ml-3 space-y-3 border-l-2 border-border pl-3">
          {thread.later.map((l) => (
            <li key={l.id}>
              <Entry entry={l} factoryId={factoryId} />
            </li>
          ))}
        </ul>
      ) : null}
      {adding ? (
        <AddForm workspaceId={workspaceId} factoryId={factoryId} about={thread.id} onDone={() => setAdding(false)} />
      ) : (
        <Button type="button" size="sm" variant="outline" onClick={() => setAdding(true)}>
          Thêm kết quả
        </Button>
      )}
    </li>
  );
}

export function DecisionsTab({ factoryId, workspaceId }: { factoryId: string; workspaceId: string }) {
  const [text, setText] = useState('');
  const [q, setQ] = useState('');
  const [maker, setMaker] = useState<MakerKind | ''>('');
  const [everywhere, setEverywhere] = useState(false);
  const [adding, setAdding] = useState(false);
  const list = useInfiniteQuery({
    queryKey: ['decisions', workspaceId, everywhere ? '' : factoryId, maker, q],
    queryFn: ({ pageParam }) =>
      listDecisions(workspaceId, { factory_id: everywhere ? '' : factoryId, made_by_kind: maker, q, before: pageParam }),
    initialPageParam: 0,
    getNextPageParam: (last) => last.next_before,
  });
  const threads = list.data?.pages.flatMap((p) => p.items) ?? [];
  return (
    <section className="space-y-3 rounded-lg border border-border bg-card p-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-base font-semibold text-foreground">Nhật ký quyết định</h2>
        <Button type="button" size="sm" onClick={() => setAdding(true)}>
          Ghi quyết định
        </Button>
      </div>
      <p className="text-sm text-muted-foreground">
        Duyệt, PR được merge hoặc bị từ chối, trả lời cho agent, đề xuất và bài học được ghi tự động. Agent nhận tối đa
        5 mục hợp với việc của nó.
      </p>
      {adding ? <AddForm workspaceId={workspaceId} factoryId={factoryId} onDone={() => setAdding(false)} /> : null}
      <form
        className="flex flex-wrap items-center gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          setQ(text.trim());
        }}
      >
        <Input
          aria-label="Tìm quyết định"
          className="max-w-xs"
          maxLength={100}
          placeholder="Từ cần tìm"
          value={text}
          onChange={(e) => setText(e.target.value)}
        />
        <select
          aria-label="Ai quyết định"
          className="rounded-md border border-border bg-background p-2 text-sm text-foreground"
          value={maker}
          onChange={(e) => setMaker(e.target.value as MakerKind | '')}
        >
          <option value="">Tất cả</option>
          {Object.entries(MAKER).map(([kind, label]) => (
            <option key={kind} value={kind}>
              {label}
            </option>
          ))}
        </select>
        <label className="flex items-center gap-1 text-sm text-foreground">
          <input type="checkbox" checked={everywhere} onChange={(e) => setEverywhere(e.target.checked)} />
          Cả workspace
        </label>
        <Button type="submit" size="sm" variant="outline">
          Tìm
        </Button>
      </form>
      {list.error ? <QueryErrorBanner resource="nhật ký quyết định" error={list.error} /> : null}
      {list.isSuccess && threads.length === 0 ? (
        <p className="text-sm text-muted-foreground">Không có quyết định nào.</p>
      ) : null}
      <ul className="space-y-2">
        {threads.map((t) => (
          <ThreadRow key={t.id} thread={t} workspaceId={workspaceId} factoryId={factoryId} />
        ))}
      </ul>
      {list.hasNextPage ? (
        <Button type="button" size="sm" variant="outline" disabled={list.isFetchingNextPage} onClick={() => void list.fetchNextPage()}>
          Xem thêm
        </Button>
      ) : null}
    </section>
  );
}
