import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  clearEngineOutage,
  decideLesson,
  decideProposal,
  getAutonomy,
  getReport,
  listEngineOutages,
  listLessons,
  listProposals,
  listPublications,
  promoteLesson,
  saveAutonomy,
  type AcceptancePolicy,
  type AutonomySettings,
  type LessonItem,
  type Proposal,
  type Publication,
} from '~/api/autonomy';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { emitToast } from '~/components/ToastHost';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';

const PR_STATE: Record<Publication['state'], string> = {
  pending: 'Đang mở PR',
  open: 'Chờ duyệt',
  revising: 'Agent đang sửa',
  merged: 'Đã merge',
  closed: 'Bị từ chối',
  failed: 'Không mở được PR',
};
const LESSON_KIND: Record<LessonItem['lesson']['kind'], string> = {
  rejected: 'PR bị từ chối',
  corrected: 'Người duyệt yêu cầu sửa',
  reverted: 'Bị hoàn tác sau merge',
  stuck: 'Không qua kiểm chứng',
  solved: 'Hỏng trước, sửa được sau',
};
const LESSON_STATE: Record<LessonItem['lesson']['state'], string> = {
  candidate: 'Chờ duyệt',
  active: 'Đang dùng',
  retired: 'Đã loại',
};
const AFTERMATH: Record<string, string> = {
  clean: 'ổn sau 24 giờ',
  reverted: 'đã bị hoàn tác',
  broke_main: 'làm hỏng CI của nhánh chính',
  no_data: 'không có dữ liệu sau merge',
};

const RISK: Record<Proposal['risk'], string> = { low: 'thấp', medium: 'trung bình', high: 'cao' };
const WAITING_FOR: Record<string, string> = {
  policy_off: 'Factory này không tự nhận việc',
  policy_expired: 'Chính sách tự nhận đã hết hạn',
  policy_used_up: 'Đã nhận đủ tổng số lần',
  max_open: 'Đã đủ số việc đang mở',
  source: 'Nguồn này không được tự nhận',
  path: 'Có file ngoài vùng được tự nhận',
  risk: 'Rủi ro cao hơn mức được tự nhận',
};

// The address comes from GitHub through the gateway; never follow another scheme.
const safeURL = (url?: string) => (url?.startsWith('https://') ? url : undefined);
const names = (text: string) => text.split(/[\s,]+/).filter(Boolean);
const fail = (err: Error) => emitToast(err.message);

function SettingsForm({ factoryId, settings }: { factoryId: string; settings: AutonomySettings }) {
  const qc = useQueryClient();
  const [assigners, setAssigners] = useState(settings.assigners.join(', '));
  const [reviewers, setReviewers] = useState(settings.reviewers.join(', '));
  const [limit, setLimit] = useState(String(settings.daily_limit_usd));
  const [maxPRs, setMaxPRs] = useState(String(settings.max_open_prs));
  const save = useMutation({
    mutationFn: () =>
      saveAutonomy(factoryId, {
        assigners: names(assigners),
        reviewers: names(reviewers),
        daily_limit_usd: Number(limit),
        max_open_prs: Number(maxPRs),
      }),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['autonomy', factoryId] });
      emitToast('Đã lưu');
    },
    onError: fail,
  });
  const field = (label: string, hint: string, value: string, set: (v: string) => void, type = 'text') => (
    <label className="block space-y-1 text-sm">
      <span className="font-medium text-foreground">{label}</span>
      <Input type={type} min={0} value={value} onChange={(e) => set(e.target.value)} />
      <span className="block text-xs text-muted-foreground">{hint}</span>
    </label>
  );
  return (
    <form
      className="space-y-3"
      onSubmit={(e) => {
        e.preventDefault();
        save.mutate();
      }}
    >
      <div className="grid gap-3 md:grid-cols-2">
        {field('Người giao việc', 'Login GitHub. Nhãn do họ gắn trên issue sẽ khởi động việc. Trống: không ai.', assigners, setAssigners)}
        {field('Người duyệt', 'Login GitHub. Yêu cầu sửa của họ trên PR được gửi lại cho agent. Trống: không ai.', reviewers, setReviewers)}
        {field('Trần chi phí mỗi ngày (USD)', '0 nghĩa là không giới hạn. Tính theo ngày UTC.', limit, setLimit, 'number')}
        {field('Số PR mở tối đa', 'Đủ số này thì factory ngừng nhận việc mới.', maxPRs, setMaxPRs, 'number')}
      </div>
      <Button type="submit" size="sm" disabled={save.isPending}>
        {save.isPending ? 'Đang lưu…' : 'Lưu'}
      </Button>
    </form>
  );
}

function PolicyForm({ factoryId, settings }: { factoryId: string; settings: AutonomySettings & { acceptance: AcceptancePolicy } }) {
  const qc = useQueryClient();
  const policy = settings.acceptance;
  const [auto, setAuto] = useState(policy.auto);
  const [sources, setSources] = useState(policy.sources.join(', '));
  const [paths, setPaths] = useState(policy.paths.join(', '));
  const [risk, setRisk] = useState(policy.max_risk);
  const [maxOpen, setMaxOpen] = useState(String(policy.max_open));
  const [maxTotal, setMaxTotal] = useState(String(policy.max_total));
  const [until, setUntil] = useState(policy.expires_at?.slice(0, 10) ?? '');
  const save = useMutation({
    mutationFn: () => {
      const { assigners, reviewers, daily_limit_usd, max_open_prs } = settings;
      return saveAutonomy(factoryId, {
        assigners, reviewers, daily_limit_usd, max_open_prs,
        acceptance: {
          auto, sources: names(sources), paths: names(paths), max_risk: risk,
          max_open: Number(maxOpen), max_total: Number(maxTotal),
          expires_at: until ? `${until}T23:59:59Z` : null,
        },
      });
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['autonomy', factoryId] });
      emitToast('Đã lưu chính sách');
    },
    onError: fail,
  });
  const field = (label: string, hint: string, value: string, set: (v: string) => void, type = 'text') => (
    <label className="block space-y-1 text-sm">
      <span className="font-medium text-foreground">{label}</span>
      <Input type={type} min={type === 'number' ? 0 : undefined} value={value} onChange={(e) => set(e.target.value)} />
      <span className="block text-xs text-muted-foreground">{hint}</span>
    </label>
  );
  return (
    <form
      className="space-y-3"
      onSubmit={(e) => {
        e.preventDefault();
        save.mutate();
      }}
    >
      <label className="flex items-center gap-2 text-sm font-medium text-foreground">
        <input type="checkbox" checked={auto} onChange={(e) => setAuto(e.target.checked)} />
        Tự nhận đề xuất trong giới hạn dưới đây
      </label>
      {auto ? (
        <div className="grid gap-3 md:grid-cols-2">
          {field('Lịch quét được tự nhận', 'Tên automation, ví dụ scan-bugs. Trống: mọi lịch quét.', sources, setSources)}
          {field('Vùng file được tự nhận', 'Ví dụ docs/**, internal/router/*.go. Mọi file của đề xuất phải nằm trong đó. Trống: mọi file.', paths, setPaths)}
          <label className="block space-y-1 text-sm">
            <span className="font-medium text-foreground">Rủi ro cao nhất</span>
            <select
              className="block h-9 w-full rounded-md border border-border bg-background px-2 text-sm text-foreground"
              value={risk}
              onChange={(e) => setRisk(e.target.value as AcceptancePolicy['max_risk'])}
            >
              <option value="low">Thấp: chỉ tài liệu và file tĩnh</option>
              <option value="medium">Trung bình: code thường</option>
              <option value="high">Cao: cả đăng nhập, migration, bí mật, CI</option>
            </select>
          </label>
          {field('Số việc mở tối đa', 'Việc từ đề xuất đã nhận mà chưa xong. 0 nghĩa là không giới hạn.', maxOpen, setMaxOpen, 'number')}
          {field('Tổng số lần tự nhận', `Đã dùng ${policy.accepted ?? 0}. Lưu chính sách thì đếm lại từ 0. 0 nghĩa là không giới hạn.`, maxTotal, setMaxTotal, 'number')}
          {field('Hết hạn', 'Hết ngày này (UTC) thì đề xuất lại chờ người. Trống: không hết hạn.', until, setUntil, 'date')}
        </div>
      ) : null}
      <Button type="submit" size="sm" disabled={save.isPending}>
        Lưu chính sách
      </Button>
    </form>
  );
}

function ProposalRow({ factoryId, proposal: p }: { factoryId: string; proposal: Proposal }) {
  const qc = useQueryClient();
  const [reason, setReason] = useState('');
  const decide = useMutation({
    mutationFn: (state: 'accepted' | 'refused') => decideProposal(factoryId, p.id, state, reason.trim()),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['proposals', factoryId] });
      void qc.invalidateQueries({ queryKey: ['factory-report', factoryId] });
    },
    onError: fail,
  });
  if (p.state !== 'waiting') {
    return (
      <li className="py-2 text-sm">
        <Badge variant={p.state === 'accepted' ? 'success' : 'secondary'}>{p.state === 'accepted' ? 'Đã nhận' : 'Đã từ chối'}</Badge>{' '}
        {p.title}
        <span className="block text-xs text-muted-foreground">
          {p.decided_by === 'policy' ? 'Chính sách tự nhận' : p.decided_by}
          {p.decided_at ? ` · ${new Date(p.decided_at).toLocaleString('vi-VN')}` : ''}
          {p.reason ? ` · ${p.reason}` : ''}
          {p.work_item_id ? ` · ${p.work_item_id}` : ''}
        </span>
      </li>
    );
  }
  return (
    <li className="space-y-2 py-3 text-sm">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-medium text-foreground">{p.title}</span>
        <Badge variant={p.risk === 'high' ? 'destructive' : 'outline'}>rủi ro {RISK[p.risk]}</Badge>
        <span className="text-xs text-muted-foreground">
          {p.source} · {new Date(p.created_at).toLocaleString('vi-VN')}
          {p.waiting_for ? ` · ${WAITING_FOR[p.waiting_for] ?? p.waiting_for}` : ''}
        </span>
      </div>
      <p className="whitespace-pre-wrap break-words text-foreground">{p.body}</p>
      <p className="break-words text-xs text-muted-foreground">File: {p.files.join(', ')}</p>
      <details>
        <summary className="cursor-pointer text-xs">Bằng chứng</summary>
        <pre className="overflow-x-auto whitespace-pre-wrap break-words text-xs">{p.evidence}</pre>
      </details>
      <Input aria-label={`Lý do cho ${p.title}`} placeholder="Lý do (bắt buộc khi từ chối)" maxLength={2000} value={reason} onChange={(e) => setReason(e.target.value)} />
      <div className="flex flex-wrap gap-2">
        <Button type="button" size="sm" disabled={decide.isPending} onClick={() => decide.mutate('accepted')}>
          Nhận việc này
        </Button>
        <Button type="button" size="sm" variant="outline" disabled={decide.isPending || !reason.trim()} onClick={() => decide.mutate('refused')}>
          Từ chối
        </Button>
      </div>
    </li>
  );
}

function LessonRow({ factoryId, item }: { factoryId: string; item: LessonItem }) {
  const qc = useQueryClient();
  const { lesson, advice } = item;
  const [text, setText] = useState(lesson.lesson);
  const decide = useMutation({
    mutationFn: (state: 'active' | 'retired') => decideLesson(factoryId, lesson.id, state, text.trim()),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['lessons', factoryId] }),
    onError: fail,
  });
  const promote = useMutation({
    mutationFn: () => promoteLesson(factoryId, lesson.id),
    onSuccess: () => emitToast('Đã tạo việc ghi bài học vào tài liệu'),
    onError: fail,
  });
  const s = lesson.stats;
  const url = safeURL(lesson.evidence_url);
  return (
    <li className="space-y-2 rounded-lg border border-border p-3">
      <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
        <Badge variant={lesson.state === 'candidate' ? 'warning' : lesson.state === 'active' ? 'success' : 'secondary'}>
          {LESSON_STATE[lesson.state]}
        </Badge>
        <span>{LESSON_KIND[lesson.kind]}</span>
        {url ? (
          <a className="underline" href={url} target="_blank" rel="noopener noreferrer">
            Bằng chứng
          </a>
        ) : null}
        {s.uses > 0 ? (
          <span>
            Qua kiểm chứng: {s.passed}/{s.uses} khi có bài học, {s.held_out_passed}/{s.held_out} khi không có
          </span>
        ) : null}
        {advice === 'retire' || lesson.retire_proposed === 'no_better' ? (
          <Badge variant="outline">Chưa thấy tác dụng, nên loại</Badge>
        ) : null}
        {lesson.retire_proposed === 'unused' ? <Badge variant="outline">Lâu không dùng, nên loại</Badge> : null}
        {advice === 'promote' ? <Badge variant="outline">Đã dùng tốt, nên ghi vào tài liệu</Badge> : null}
      </div>
      {lesson.state === 'candidate' ? (
        <textarea
          aria-label="Nội dung bài học"
          className="w-full rounded-md border border-border bg-background p-2 text-sm text-foreground"
          rows={3}
          maxLength={2000}
          value={text}
          onChange={(e) => setText(e.target.value)}
        />
      ) : (
        <p className="whitespace-pre-wrap text-sm text-foreground">{lesson.lesson}</p>
      )}
      <div className="flex flex-wrap gap-2">
        {lesson.state !== 'active' ? (
          <Button type="button" size="sm" disabled={decide.isPending || !text.trim()} onClick={() => decide.mutate('active')}>
            Dùng bài học này
          </Button>
        ) : (
          <Button type="button" size="sm" variant="outline" disabled={promote.isPending} onClick={() => promote.mutate()}>
            Ghi vào tài liệu
          </Button>
        )}
        {lesson.retire_proposed ? (
          <Button type="button" size="sm" variant="outline" disabled={decide.isPending} onClick={() => decide.mutate('active')}>
            Giữ lại
          </Button>
        ) : null}
        {lesson.state !== 'retired' ? (
          <Button type="button" size="sm" variant="outline" disabled={decide.isPending} onClick={() => decide.mutate('retired')}>
            Loại
          </Button>
        ) : null}
      </div>
    </li>
  );
}

function EngineOutages({ factoryId }: { factoryId: string }) {
  const qc = useQueryClient();
  const outages = useQuery({
    queryKey: ['engine-quota', factoryId],
    queryFn: () => listEngineOutages(factoryId),
    refetchInterval: 30_000,
  });
  const clear = useMutation({
    mutationFn: (engine: string) => clearEngineOutage(factoryId, engine),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['engine-quota', factoryId] });
      emitToast('Việc đang chờ sẽ chạy lại trong ít phút');
    },
    onError: fail,
  });
  if (outages.error) return <QueryErrorBanner resource="hạn mức engine" error={outages.error} />;
  if (!outages.data?.items.length) return null;
  return (
    <section className="space-y-3 rounded-lg border border-border bg-card p-4">
      <h2 className="text-base font-semibold text-foreground">Engine hết hạn mức</h2>
      <ul className="divide-y divide-border">
        {outages.data.items.map((o) => (
          <li key={o.engine} className="flex flex-wrap items-center justify-between gap-2 py-2 text-sm">
            <div className="space-y-1">
              <div className="flex flex-wrap items-center gap-2">
                <Badge variant={o.confirmed ? 'destructive' : 'warning'}>{o.engine}</Badge>
                <span>
                  {o.reset_known ? 'Mở lại lúc' : 'Không rõ giờ mở lại, thử lại lúc'} {new Date(o.until).toLocaleString('vi-VN')}
                </span>
              </div>
              <p className="text-xs text-muted-foreground">
                {o.confirmed
                  ? 'Cả workspace đang chờ engine này.'
                  : 'Mới một việc báo hết, chỉ việc đó chờ. Các việc khác vẫn chạy.'}{' '}
                Số việc đang chờ: {o.waiting}.
              </p>
              {o.message ? <p className="break-words text-xs text-muted-foreground">{o.message}</p> : null}
            </div>
            <Button type="button" size="sm" variant="outline" disabled={clear.isPending} onClick={() => clear.mutate(o.engine)}>
              Chạy lại ngay
            </Button>
          </li>
        ))}
      </ul>
    </section>
  );
}

export function AutonomyTab({ factoryId }: { factoryId: string }) {
  const settings = useQuery({ queryKey: ['autonomy', factoryId], queryFn: () => getAutonomy(factoryId) });
  const report = useQuery({ queryKey: ['factory-report', factoryId], queryFn: () => getReport(factoryId) });
  const proposals = useQuery({ queryKey: ['proposals', factoryId], queryFn: () => listProposals(factoryId) });
  const pulls = useQuery({ queryKey: ['publications', factoryId], queryFn: () => listPublications(factoryId) });
  const lessons = useQuery({ queryKey: ['lessons', factoryId], queryFn: () => listLessons(factoryId) });
  const section = 'space-y-3 rounded-lg border border-border bg-card p-4';
  const heading = 'text-base font-semibold text-foreground';
  return (
    <div className="space-y-4">
      <EngineOutages factoryId={factoryId} />

      <section className={section}>
        <h2 className={heading}>24 giờ qua</h2>
        {report.error ? <QueryErrorBanner resource="báo cáo" error={report.error} /> : null}
        <pre className="whitespace-pre-wrap break-words font-sans text-sm text-foreground">{report.data?.text}</pre>
      </section>

      <section className={section}>
        <h2 className={heading}>Đề xuất</h2>
        <p className="text-sm text-muted-foreground">
          Việc factory tự tìm ra khi quét. Chưa nhận thì chưa chạy và chưa tốn gì. Quá 30 ngày thì tự hết hạn.
        </p>
        {proposals.error ? <QueryErrorBanner resource="đề xuất" error={proposals.error} /> : null}
        {proposals.data?.items.length === 0 ? <p className="text-sm text-muted-foreground">Chưa có đề xuất nào.</p> : null}
        <ul className="divide-y divide-border">
          {proposals.data?.items.map((p) => <ProposalRow key={p.id} factoryId={factoryId} proposal={p} />)}
        </ul>
        {settings.data?.settings.acceptance ? (
          <PolicyForm factoryId={factoryId} settings={{ ...settings.data.settings, acceptance: settings.data.settings.acceptance }} />
        ) : null}
      </section>

      <section className={section}>
        <h2 className={heading}>Pull request</h2>
        {pulls.error ? <QueryErrorBanner resource="pull request" error={pulls.error} /> : null}
        {pulls.data?.items.length === 0 ? (
          <p className="text-sm text-muted-foreground">Chưa có pull request nào.</p>
        ) : null}
        <ul className="divide-y divide-border">
          {pulls.data?.items.map((p) => {
            const url = safeURL(p.pr_url);
            return (
              <li key={p.work_item_id} className="space-y-1 py-2 text-sm">
                <div className="flex flex-wrap items-center gap-2">
                  <Badge variant={p.state === 'open' ? 'warning' : p.state === 'failed' ? 'destructive' : 'secondary'}>
                    {PR_STATE[p.state]}
                  </Badge>
                  {url ? (
                    <a className="underline" href={url} target="_blank" rel="noopener noreferrer">
                      #{p.pr_number} {p.card.why}
                    </a>
                  ) : (
                    <span>{p.card.why}</span>
                  )}
                  <span className="text-xs text-muted-foreground">
                    rủi ro {p.card.risk_level}
                    {p.ci_state ? ` · CI ${p.ci_state}` : ''}
                    {p.revisions ? ` · đã sửa ${p.revisions} lần` : ''}
                    {p.aftermath ? ` · ${AFTERMATH[p.aftermath] ?? p.aftermath}` : ''}
                  </span>
                </div>
                {p.last_error ? <p className="break-words text-xs text-muted-foreground">{p.last_error}</p> : null}
              </li>
            );
          })}
        </ul>
      </section>

      <section className={section}>
        <h2 className={heading}>Bài học</h2>
        <p className="text-sm text-muted-foreground">
          Rút ra từ PR bị từ chối, bị sửa hoặc bị hoàn tác. Agent chỉ nhận bài học bạn đã duyệt.
        </p>
        {lessons.error ? <QueryErrorBanner resource="bài học" error={lessons.error} /> : null}
        {lessons.data?.items.length === 0 ? (
          <p className="text-sm text-muted-foreground">Chưa có bài học nào.</p>
        ) : null}
        <ul className="space-y-2">
          {lessons.data?.items.map((item) => <LessonRow key={item.lesson.id} factoryId={factoryId} item={item} />)}
        </ul>
      </section>

      <section className={section}>
        <h2 className={heading}>Quyền và giới hạn</h2>
        {settings.error ? <QueryErrorBanner resource="cài đặt" error={settings.error} /> : null}
        {settings.data ? (
          <>
            <p className="text-sm text-muted-foreground">
              Đã dùng hôm nay: {settings.data.spent_today_usd.toFixed(2)} USD
            </p>
            <SettingsForm factoryId={factoryId} settings={settings.data.settings} />
          </>
        ) : null}
      </section>
    </div>
  );
}
