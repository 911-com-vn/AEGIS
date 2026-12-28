import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  listSkillEvalInputs,
  listSkillRevisions,
  listWorkerInstructionRevisions,
  restoreSkillRevision,
  runSkillEvalInput,
  saveSkillEvalInput,
  saveSkillRevision,
} from '~/api/paperclip_waves';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '~/components/ui/card';
import { Input } from '~/components/ui/input';
import { Label } from '~/components/ui/label';
import { emitToast } from '~/components/ToastHost';

/**
 * Paperclip Wave 8 (#10 Skill Version History & 1-Click Restore,
 * #11 Skill Studio Saved Eval Inputs, #12 Worker Instruction Revisions).
 */
export function SkillStudioPanel({
  factoryId,
  workspaceId,
  workerName,
}: {
  factoryId: string;
  workspaceId: string;
  workerName?: string | null;
}) {
  const qc = useQueryClient();
  const [skillName, setSkillName] = useState('code-review');
  const [revContent, setRevContent] = useState('');
  const [revNote, setRevNote] = useState('');

  const [evalTitle, setEvalTitle] = useState('');
  const [evalPrompt, setEvalPrompt] = useState('');
  const [evalExpected, setEvalExpected] = useState('');
  const [candidateOutputs, setCandidateOutputs] = useState<Record<string, string>>({});

  const activeWorker = workerName || 'foreman';

  const revisionsQuery = useQuery({
    queryKey: ['skill-revisions', workspaceId, skillName],
    queryFn: () => listSkillRevisions(skillName.trim() || 'code-review', workspaceId),
    retry: false,
  });

  const evalsQuery = useQuery({
    queryKey: ['skill-eval-inputs', workspaceId, skillName],
    queryFn: () => listSkillEvalInputs(skillName.trim() || 'code-review', workspaceId),
    retry: false,
  });

  const workerRevQuery = useQuery({
    queryKey: ['worker-instruction-revisions', factoryId, activeWorker],
    queryFn: () => listWorkerInstructionRevisions(factoryId, activeWorker),
    retry: false,
  });

  const saveRevMut = useMutation({
    mutationFn: () =>
      saveSkillRevision(skillName.trim() || 'code-review', {
        workspace_id: workspaceId,
        content: revContent.trim(),
        change_note: revNote.trim(),
      }),
    onSuccess: (res) => {
      setRevContent('');
      setRevNote('');
      void qc.invalidateQueries({ queryKey: ['skill-revisions', workspaceId, skillName] });
      emitToast(`Đã lưu revision v${res.revision.version} cho skill ${skillName}.`, 'success');
    },
    onError: (err) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const restoreRevMut = useMutation({
    mutationFn: (version: number) =>
      restoreSkillRevision(skillName.trim() || 'code-review', version, workspaceId),
    onSuccess: (res, version) => {
      void qc.invalidateQueries({ queryKey: ['skill-revisions', workspaceId, skillName] });
      emitToast(`Đã khôi phục v${version} → tạo v${res.revision.version}.`, 'success');
    },
    onError: (err) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const saveEvalMut = useMutation({
    mutationFn: () =>
      saveSkillEvalInput(skillName.trim() || 'code-review', {
        workspace_id: workspaceId,
        title: evalTitle.trim(),
        input_prompt: evalPrompt.trim(),
        expected_assertions: evalExpected
          .split(',')
          .map((s) => s.trim())
          .filter(Boolean),
      }),
    onSuccess: () => {
      setEvalTitle('');
      setEvalPrompt('');
      setEvalExpected('');
      void qc.invalidateQueries({ queryKey: ['skill-eval-inputs', workspaceId, skillName] });
      emitToast('Đã lưu Eval Input mới.', 'success');
    },
    onError: (err) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const runEvalMut = useMutation({
    mutationFn: ({ evalId, output }: { evalId: string; output: string }) =>
      runSkillEvalInput(skillName.trim() || 'code-review', evalId, output),
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: ['skill-eval-inputs', workspaceId, skillName] });
      emitToast(
        res.passed ? 'Eval PASS!' : 'Eval FAIL (không khớp expected_contains).',
        res.passed ? 'success' : 'error',
      );
    },
    onError: (err) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const revisions = revisionsQuery.data?.revisions ?? [];
  const evalInputs = evalsQuery.data?.eval_inputs ?? [];
  const workerRevisions = workerRevQuery.data?.revisions ?? [];

  return (
    <Card data-testid="skill-studio-panel">
      <CardHeader className="pb-3">
        <CardTitle className="text-lg">Skill Studio: Lịch sử Phiên bản & Eval Inputs</CardTitle>
        <CardDescription>
          Quản lý phiên bản skill (#10), bộ test mẫu Eval (#11) và lịch sử chỉ dẫn Worker (#12).
        </CardDescription>
      </CardHeader>
      <CardContent className="space-y-5">
        <div className="flex flex-wrap items-end gap-2">
          <div className="space-y-1">
            <Label htmlFor="studio-skill-name" className="text-xs">
              Tên Skill
            </Label>
            <Input
              id="studio-skill-name"
              className="h-8 w-56 text-xs"
              value={skillName}
              onChange={(e) => setSkillName(e.target.value)}
            />
          </div>
          <Badge variant="outline">Workspace: {workspaceId}</Badge>
          <Badge variant="secondary">Worker: {activeWorker}</Badge>
        </div>

        {/* #10 Skill Revisions */}
        <div className="rounded-md border border-border p-3 space-y-3">
          <div className="text-xs font-semibold">Lịch sử Phiên bản Skill (#10)</div>
          <div className="grid grid-cols-1 md:grid-cols-3 gap-2">
            <div className="md:col-span-2 space-y-1">
              <Label htmlFor="studio-rev-content" className="text-[11px]">
                Nội dung SKILL.md
              </Label>
              <textarea
                id="studio-rev-content"
                rows={2}
                className="w-full rounded-md border border-input bg-background px-3 py-2 text-xs"
                placeholder="# Skill instructions..."
                value={revContent}
                onChange={(e) => setRevContent(e.target.value)}
              />
            </div>
            <div className="space-y-1">
              <Label htmlFor="studio-rev-note" className="text-[11px]">
                Ghi chú thay đổi
              </Label>
              <Input
                id="studio-rev-note"
                className="h-8 text-xs"
                placeholder="VD: Bổ sung quy tắc review"
                value={revNote}
                onChange={(e) => setRevNote(e.target.value)}
              />
              <Button
                type="button"
                size="sm"
                className="w-full mt-1"
                disabled={!revContent.trim() || saveRevMut.isPending}
                onClick={() => saveRevMut.mutate()}
              >
                Lưu Revision
              </Button>
            </div>
          </div>

          {revisions.length === 0 ? (
            <p className="text-xs text-muted-foreground">Chưa có revision nào cho skill này.</p>
          ) : (
            <div className="space-y-1.5">
              {revisions.map((r) => (
                <div
                  key={r.version}
                  className="flex items-center justify-between gap-2 rounded border border-border px-2.5 py-1.5 text-xs"
                >
                  <div className="min-w-0">
                    <Badge variant="secondary" className="mr-2">
                      v{r.version}
                    </Badge>
                    <span className="font-mono">{r.change_note || '—'}</span>
                    <span className="ml-2 text-muted-foreground truncate">
                      ({r.content.slice(0, 60)})
                    </span>
                  </div>
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    disabled={restoreRevMut.isPending}
                    onClick={() => restoreRevMut.mutate(r.version)}
                  >
                    Restore v{r.version}
                  </Button>
                </div>
              ))}
            </div>
          )}
        </div>

        {/* #11 Saved Eval Inputs */}
        <div className="rounded-md border border-border p-3 space-y-3">
          <div className="text-xs font-semibold">Saved Eval Inputs (#11)</div>
          <div className="grid grid-cols-1 md:grid-cols-3 gap-2">
            <Input
              aria-label="Eval title"
              className="h-8 text-xs"
              placeholder="Tên test case"
              value={evalTitle}
              onChange={(e) => setEvalTitle(e.target.value)}
            />
            <Input
              aria-label="Eval prompt"
              className="h-8 text-xs"
              placeholder="Input prompt"
              value={evalPrompt}
              onChange={(e) => setEvalPrompt(e.target.value)}
            />
            <div className="flex gap-1.5">
              <Input
                aria-label="Expected contains"
                className="h-8 text-xs"
                placeholder="Expected contains"
                value={evalExpected}
                onChange={(e) => setEvalExpected(e.target.value)}
              />
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={!evalTitle.trim() || saveEvalMut.isPending}
                onClick={() => saveEvalMut.mutate()}
              >
                Lưu Eval
              </Button>
            </div>
          </div>

          {evalInputs.length === 0 ? (
            <p className="text-xs text-muted-foreground">Chưa có test case Eval nào.</p>
          ) : (
            <div className="space-y-2">
              {evalInputs.map((ev) => (
                <div
                  key={ev.id}
                  className="rounded border border-border p-2 text-xs space-y-1.5"
                >
                  <div className="flex items-center justify-between gap-2">
                    <span className="font-medium">{ev.title}</span>
                    {ev.last_run_status === 'pass' || ev.last_run_status === 'fail' ? (
                      <Badge variant={ev.last_run_status === 'pass' ? 'success' : 'destructive'}>
                        {ev.last_run_status === 'pass' ? 'PASS' : 'FAIL'}
                      </Badge>
                    ) : (
                      <Badge variant="outline">Chưa chạy</Badge>
                    )}
                  </div>
                  <div className="text-[11px] text-muted-foreground">
                    Expected: <code>{(ev.expected_assertions ?? []).join(', ') || '—'}</code>
                  </div>
                  <div className="flex gap-2">
                    <Input
                      aria-label={`Candidate output for ${ev.title}`}
                      className="h-7 text-xs"
                      placeholder="Nhập candidate output để chấm..."
                      value={candidateOutputs[ev.id] ?? ''}
                      onChange={(e) =>
                        setCandidateOutputs((prev) => ({ ...prev, [ev.id]: e.target.value }))
                      }
                    />
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={runEvalMut.isPending}
                      onClick={() =>
                        runEvalMut.mutate({
                          evalId: ev.id,
                          output: candidateOutputs[ev.id] ?? '',
                        })
                      }
                    >
                      Run Eval
                    </Button>
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>

        {/* #12 Worker Instruction Revisions */}
        <div className="rounded-md border border-border p-3 space-y-2">
          <div className="text-xs font-semibold">
            Lịch sử Chỉ dẫn Worker ({activeWorker}) (#12)
          </div>
          {workerRevisions.length === 0 ? (
            <p className="text-xs text-muted-foreground">
              Chưa có revision chỉ dẫn nào cho worker <code>{activeWorker}</code>.
            </p>
          ) : (
            <ul className="space-y-1 text-xs">
              {workerRevisions.map((wr) => (
                <li key={wr.version} className="font-mono">
                  v{wr.version} · {wr.change_note || 'updated'}
                </li>
              ))}
            </ul>
          )}
        </div>
      </CardContent>
    </Card>
  );
}
