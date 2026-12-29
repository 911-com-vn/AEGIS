import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  approveProposal,
  conflictRevision,
  deletePlaybook,
  diffPlaybook,
  getPlaybook,
  getPlaybookHistory,
  listPlaybooks,
  listProposals,
  refuseProposal,
  restorePlaybook,
  savePlaybook,
  type DiffLine,
  type PlaybookProposal,
  type PlaybookRevision,
  type PlaybookSpace,
} from '~/api/playbooks';
import { Markdown } from '~/components/Markdown';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { emitToast } from '~/components/ToastHost';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';

const date = (iso: string) => new Date(iso).toLocaleString('vi-VN');
const fail = (err: Error) => {
  const current = conflictRevision(err);
  emitToast(current === undefined ? err.message : `Trang đã đổi, bản hiện tại là ${current}. Hãy mở lại trang rồi thử lại.`);
};
const area = 'min-h-64 w-full rounded-md border border-border bg-background p-3 font-mono text-xs';

const OP: Record<DiffLine['op'], string> = {
  ' ': 'text-muted-foreground',
  '-': 'bg-destructive/10 text-destructive',
  '+': 'bg-primary/10 text-foreground',
  '@': 'text-muted-foreground italic',
};

function Diff({ lines }: { lines: DiffLine[] }) {
  return (
    <div aria-label="Khác biệt" className="max-h-96 overflow-auto rounded border border-border p-2 font-mono text-xs">
      {lines.map((l, i) => (
        <div key={i} className={`whitespace-pre-wrap ${OP[l.op]}`}>
          {l.op === '@' ? `… ${l.text} dòng không đổi` : `${l.op} ${l.text}`}
        </div>
      ))}
    </div>
  );
}

/**
 * Edits a text that is based on a revision. If someone else saved meanwhile the
 * draft stays, and the person sees the other text and merges.
 */
function Editor({
  space, path, base, current, text, saveLabel, save, done, cancel,
}: {
  space: PlaybookSpace;
  path: string;
  base: number;
  /** The revision that is current, if it is known to be another one. */
  current?: number;
  text: string;
  saveLabel: string;
  save: (base: number, content: string, comment: string) => Promise<unknown>;
  done: () => void;
  cancel: () => void;
}) {
  const [draft, setDraft] = useState(text);
  const [comment, setComment] = useState('');
  const [basedOn, setBasedOn] = useState(base);
  const [conflict, setConflict] = useState(current !== undefined && current !== base ? current : undefined);
  const theirs = useQuery({
    queryKey: ['playbook', space, path, conflict],
    queryFn: () => getPlaybook(space, path, conflict),
    enabled: !!conflict,
  });
  const changes = useQuery({
    queryKey: ['playbook-diff', space, path, basedOn, conflict],
    queryFn: () => diffPlaybook(space, path, basedOn, conflict!),
    enabled: !!conflict && basedOn > 0 && basedOn !== conflict,
    retry: false, // the old revision may be gone
  });
  const mutation = useMutation({
    mutationFn: () => save(basedOn, draft, comment.trim()),
    onSuccess: done,
    onError: (err: Error) => {
      const now = conflictRevision(err);
      if (now === undefined) fail(err);
      else setConflict(now);
    },
  });
  return (
    <div className="space-y-3">
      {conflict !== undefined && (
        <div role="alert" className="space-y-2 rounded-md border border-destructive p-3 text-sm">
          <p>
            {conflict === 0 ? 'Chưa có trang này, nên lưu sẽ tạo trang mới. ' : basedOn > 0 ? `Trang đã có bản ${conflict}, còn bạn sửa từ bản ${basedOn}. ` : `Trang này đã có, bản hiện tại là ${conflict}. `}
            Phần bạn viết vẫn còn ở dưới. Hãy đưa thay đổi của người khác vào đó rồi lưu.
          </p>
          {changes.data ? <Diff lines={changes.data.lines} /> : null}
          {theirs.data?.page.deleted ? <p>Bản {conflict} là bản xóa trang.</p> : null}
          {theirs.data && !theirs.data.page.deleted ? (
            <textarea aria-label={`Nội dung bản ${conflict}`} readOnly className={area} value={theirs.data.page.content} />
          ) : null}
          <Button
            size="sm" variant="outline" disabled={conflict > 0 && !theirs.data}
            onClick={() => {
              setBasedOn(conflict);
              setConflict(undefined);
            }}
          >
            Đã gộp xong, cho lưu tiếp trên bản {conflict}
          </Button>
        </div>
      )}
      <textarea aria-label="Nội dung trang" className={area} value={draft} onChange={(e) => setDraft(e.target.value)} />
      <Input aria-label="Ghi chú cho bản này" placeholder="Ghi chú: vì sao sửa" value={comment} onChange={(e) => setComment(e.target.value)} />
      <div className="flex gap-2">
        <Button size="sm" disabled={!draft.trim() || conflict !== undefined || mutation.isPending} onClick={() => mutation.mutate()}>{saveLabel}</Button>
        <Button size="sm" variant="outline" onClick={cancel}>Hủy</Button>
      </div>
    </div>
  );
}

function ProposalRow({ space, item, canEdit, refresh }: { space: PlaybookSpace; item: PlaybookProposal; canEdit: boolean; refresh: () => void }) {
  const p = item.proposal;
  const [editing, setEditing] = useState(false);
  const outdated = p.base_revision !== p.current_revision;
  const approve = useMutation({
    mutationFn: () => approveProposal(space, p.id),
    onSuccess: refresh,
    onError: (err: Error) => {
      fail(err);
      refresh();
    },
  });
  const refuse = useMutation({ mutationFn: () => refuseProposal(space, p.id, ''), onSuccess: refresh, onError: fail });
  return (
    <li className="space-y-2 rounded border border-border p-3">
      <div className="flex flex-wrap items-center gap-2 text-sm">
        <span className="font-mono">{p.path}</span>
        {p.base_revision === 0 ? <Badge variant="secondary">Trang mới</Badge> : null}
        {outdated ? <Badge variant="destructive">Trang đã đổi sau đề xuất</Badge> : null}
      </div>
      <p className="whitespace-pre-wrap text-sm">{p.why}</p>
      <p className="text-xs text-muted-foreground">{p.proposed_by} · {date(p.created_at)}</p>
      <Diff lines={item.diff} />
      {editing ? (
        <Editor
          key={p.current_revision} space={space} path={p.path} base={p.base_revision} current={p.current_revision} text={p.content}
          saveLabel="Duyệt bản này" save={(base_revision, content) => approveProposal(space, p.id, { base_revision, content })}
          done={refresh} cancel={() => setEditing(false)}
        />
      ) : canEdit ? (
        <div className="flex gap-2">
          {outdated ? null : <Button size="sm" disabled={approve.isPending} onClick={() => approve.mutate()}>Duyệt</Button>}
          <Button size="sm" variant="outline" onClick={() => setEditing(true)}>{outdated ? 'Gộp rồi duyệt' : 'Sửa rồi duyệt'}</Button>
          <Button size="sm" variant="outline" disabled={refuse.isPending} onClick={() => refuse.mutate()}>Từ chối</Button>
        </div>
      ) : null}
    </li>
  );
}

function History({ space, page, canEdit, refresh }: { space: PlaybookSpace; page: PlaybookRevision; canEdit: boolean; refresh: () => void }) {
  const [shown, setShown] = useState<number>();
  const history = useQuery({ queryKey: ['playbook-history', space, page.path, page.revision], queryFn: () => getPlaybookHistory(space, page.path) });
  const diff = useQuery({
    queryKey: ['playbook-diff', space, page.path, shown, page.revision],
    queryFn: () => diffPlaybook(space, page.path, shown!, page.revision),
    enabled: shown !== undefined,
  });
  const restore = useMutation({
    mutationFn: (revision: number) => restorePlaybook(space, { path: page.path, base_revision: page.revision, revision }),
    onSuccess: refresh,
    onError: fail,
  });
  return (
    <div className="space-y-2">
      {history.error ? <QueryErrorBanner resource="lịch sử trang" error={history.error} /> : null}
      <ul className="max-h-64 space-y-1 overflow-auto text-xs">
        {history.data?.items.map((r) => (
          <li key={r.revision} className="flex flex-wrap items-center gap-2">
            <span className="font-mono">Bản {r.revision}</span>
            <span className="text-muted-foreground">
              {r.author}{r.proposed_by ? ` duyệt đề xuất của ${r.proposed_by}` : ''} · {date(r.created_at)}
            </span>
            {r.deleted ? <Badge variant="destructive">Xóa trang</Badge> : null}
            {r.comment ? <span>{r.comment}</span> : null}
            {r.revision !== page.revision ? (
              <>
                <button type="button" className="text-primary underline" onClick={() => setShown(r.revision)}>So với bản hiện tại</button>
                {canEdit && !r.deleted ? (
                  <button type="button" className="text-primary underline" disabled={restore.isPending} onClick={() => restore.mutate(r.revision)}>
                    Khôi phục
                  </button>
                ) : null}
              </>
            ) : null}
          </li>
        ))}
      </ul>
      {shown !== undefined && diff.data ? <Diff lines={diff.data.lines} /> : null}
      {diff.error ? <QueryErrorBanner resource="khác biệt" error={diff.error} /> : null}
    </div>
  );
}

/** The playbooks of a factory or workspace, and what agents propose to change. */
export function PlaybooksPanel({ space }: { space: PlaybookSpace }) {
  const qc = useQueryClient();
  const [open, setOpen] = useState<string>();
  const [mode, setMode] = useState<'read' | 'edit' | 'history' | 'new'>('read');
  const [newPath, setNewPath] = useState('');
  const list = useQuery({ queryKey: ['playbooks', space], queryFn: () => listPlaybooks(space) });
  const proposals = useQuery({ queryKey: ['playbook-proposals', space], queryFn: () => listProposals(space) });
  const page = useQuery({ queryKey: ['playbook', space, open, 0], queryFn: () => getPlaybook(space, open!), enabled: !!open });
  const refresh = () => {
    setMode('read');
    for (const key of ['playbooks', 'playbook-proposals', 'playbook']) void qc.invalidateQueries({ queryKey: [key, space] });
  };
  const remove = useMutation({
    mutationFn: (p: PlaybookRevision) => deletePlaybook(space, { path: p.path, base_revision: p.revision }),
    onSuccess: refresh,
    onError: fail,
  });
  const canEdit = list.data?.can_edit ?? false;
  const current = page.data?.page;
  const section = 'space-y-3 rounded-lg border border-border bg-card p-4';
  const heading = 'text-base font-semibold text-foreground';
  return (
    <div className="space-y-4" data-testid="playbooks-panel">
      {proposals.error ? <QueryErrorBanner resource="đề xuất sửa sổ tay" error={proposals.error} /> : null}
      {proposals.data?.items.length ? (
        <section className={section}>
          <h2 className={heading}>Agent đề xuất sửa ({proposals.data.items.length})</h2>
          <p className="text-xs text-muted-foreground">Chưa duyệt thì không agent nào thấy nội dung đề xuất.</p>
          <ul className="space-y-3">
            {proposals.data.items.map((item) => (
              <ProposalRow key={item.proposal.id} space={space} item={item} canEdit={canEdit} refresh={refresh} />
            ))}
          </ul>
        </section>
      ) : null}
      <section className={section}>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 className={heading}>Sổ tay {'factoryId' in space ? 'của factory' : 'của workspace'}</h2>
          {canEdit ? <Button size="sm" variant="outline" onClick={() => { setOpen(undefined); setMode('new'); }}>Trang mới</Button> : null}
        </div>
        <p className="text-xs text-muted-foreground">
          Agent nhận mục lục của mọi trang và toàn văn các trang trong <code>always/</code>, tối đa khoảng 1500 token cho cả factory và
          workspace. Luật và giới hạn của hệ thống luôn được ưu tiên hơn sổ tay.
        </p>
        {list.error ? <QueryErrorBanner resource="sổ tay" error={list.error} /> : null}
        {list.data?.items.length === 0 ? <p className="text-sm text-muted-foreground">Chưa có trang nào.</p> : null}
        <ul className="space-y-1">
          {list.data?.items.map((p) => (
            <li key={p.path}>
              <button
                type="button" aria-current={p.path === open}
                className={`w-full rounded px-2 py-1 text-left text-sm hover:bg-muted ${p.path === open ? 'bg-muted' : ''}`}
                onClick={() => { setOpen(p.path); setMode('read'); }}
              >
                <span className="font-mono text-xs">{p.path}</span> <span className="font-medium">{p.title}</span>
                {p.deleted ? <Badge variant="outline" className="ml-2">Đã xóa</Badge> : null}
                <span className="ml-2 text-xs text-muted-foreground">{p.first_line}</span>
              </button>
            </li>
          ))}
        </ul>
      </section>
      {mode === 'new' ? (
        <section className={section}>
          <h2 className={heading}>Trang mới</h2>
          <Input aria-label="Đường dẫn trang" placeholder="deploy/rollback.md hoặc always/quy-uoc.md" value={newPath} onChange={(e) => setNewPath(e.target.value)} />
          <Editor
            space={space} path={newPath.trim()} base={0} text="" saveLabel="Tạo trang"
            save={async (base_revision, content, comment) => {
              const saved = await savePlaybook(space, { path: newPath.trim(), base_revision, content, comment });
              setOpen(saved.page.path);
              setNewPath('');
            }}
            done={refresh} cancel={() => setMode('read')}
          />
        </section>
      ) : null}
      {page.error ? <QueryErrorBanner resource="trang sổ tay" error={page.error} /> : null}
      {open && current ? (
        <section className={section}>
          <div className="flex flex-wrap items-center gap-2">
            <h2 className={`${heading} font-mono`}>{current.path}</h2>
            <span className="text-xs text-muted-foreground">Bản {current.revision} · {current.author} · {date(current.created_at)}</span>
            {canEdit && !current.deleted ? <Button size="sm" variant="outline" onClick={() => setMode('edit')}>Sửa</Button> : null}
            <Button size="sm" variant="outline" onClick={() => setMode(mode === 'history' ? 'read' : 'history')}>Lịch sử</Button>
            {canEdit && !current.deleted ? (
              <Button size="sm" variant="outline" disabled={remove.isPending} onClick={() => remove.mutate(current)}>Xóa</Button>
            ) : null}
          </div>
          {mode === 'edit' ? (
            <Editor
              key={current.path} space={space} path={current.path} base={current.revision} text={current.content} saveLabel="Lưu"
              save={(base_revision, content, comment) => savePlaybook(space, { path: current.path, base_revision, content, comment })}
              done={refresh} cancel={() => setMode('read')}
            />
          ) : null}
          {mode === 'history' ? <History space={space} page={current} canEdit={canEdit} refresh={refresh} /> : null}
          {mode === 'read' ? (
            current.deleted ? <p className="text-sm text-muted-foreground">Trang đã xóa. Mở Lịch sử để khôi phục.</p> : <Markdown text={current.content} />
          ) : null}
        </section>
      ) : null}
    </div>
  );
}
