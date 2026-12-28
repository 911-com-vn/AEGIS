import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  addWorkItemDependency,
  getWorkItemPrivacy,
  listWorkItemDependencies,
  removeWorkItemDependency,
  resumeWorkItemBudget,
  updateWorkItemPrivacy,
} from '~/api/paperclip_waves';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { Label } from '~/components/ui/label';
import { emitToast } from '~/components/ToastHost';

/**
 * Paperclip Waves 6 & 7 (#2 Private Work Items, #3 Low-Trust Preset,
 * #7 Dependency Wake Recovery, #9 Budget Resume Continuation).
 */
export function WorkItemGovernancePanel({ workItemId }: { workItemId: string }) {
  const qc = useQueryClient();

  const privacyQuery = useQuery({
    queryKey: ['work-item-privacy', workItemId],
    queryFn: () => getWorkItemPrivacy(workItemId),
    retry: false,
  });

  const depsQuery = useQuery({
    queryKey: ['work-item-deps', workItemId],
    queryFn: () => listWorkItemDependencies(workItemId),
    retry: false,
  });

  const [visibility, setVisibility] = useState<'workspace' | 'private'>('workspace');
  const [trustTier, setTrustTier] = useState<'standard' | 'low_trust'>('standard');
  const [memberInput, setMemberInput] = useState('');
  const [depInput, setDepInput] = useState('');
  const [depError, setDepError] = useState<string | null>(null);
  const [spentTenths, setSpentTenths] = useState('50');
  const [newLimitTenths, setNewLimitTenths] = useState('120');
  const [budgetResult, setBudgetResult] = useState<string | null>(null);

  useEffect(() => {
    const p = privacyQuery.data?.privacy;
    if (!p) return;
    setVisibility(p.visibility === 'private' ? 'private' : 'workspace');
    setTrustTier(p.trust_tier === 'low_trust' ? 'low_trust' : 'standard');
    setMemberInput((p.members ?? []).map((m) => m.principal_id).join(', '));
  }, [privacyQuery.data]);

  const savePrivacyMut = useMutation({
    mutationFn: () =>
      updateWorkItemPrivacy(workItemId, {
        visibility,
        trust_tier: trustTier,
        member_ids: memberInput
          .split(',')
          .map((s) => s.trim())
          .filter(Boolean),
      }),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['work-item-privacy', workItemId] });
      emitToast('Đã cập nhật quyền riêng tư & mức tin cậy cho Work Item.', 'success');
    },
    onError: (err) => {
      emitToast(err instanceof Error ? err.message : String(err), 'error');
    },
  });

  const addDepMut = useMutation({
    mutationFn: () => addWorkItemDependency(workItemId, depInput.trim()),
    onSuccess: () => {
      setDepInput('');
      setDepError(null);
      void qc.invalidateQueries({ queryKey: ['work-item-deps', workItemId] });
      emitToast('Đã thêm phụ thuộc Work Item.', 'success');
    },
    onError: (err) => {
      const msg = err instanceof Error ? err.message : String(err);
      setDepError(msg);
      emitToast(`Không thể thêm phụ thuộc: ${msg}`, 'error');
    },
  });

  const removeDepMut = useMutation({
    mutationFn: (depId: string) => removeWorkItemDependency(workItemId, depId),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['work-item-deps', workItemId] });
      emitToast('Đã xoá phụ thuộc.', 'success');
    },
    onError: (err) => {
      emitToast(err instanceof Error ? err.message : String(err), 'error');
    },
  });

  const budgetResumeMut = useMutation({
    mutationFn: () =>
      resumeWorkItemBudget(
        workItemId,
        Math.max(0, Number(spentTenths) || 0),
        Math.max(0, Number(newLimitTenths) || 0),
      ),
    onSuccess: (res) => {
      const msg = res.can_resume
        ? `Cho phép tiếp tục chạy (còn ${res.remaining_tenths ?? 0} tenths).`
        : `Chưa đủ ngân sách: ${res.reason ?? 'limit too low'}`;
      setBudgetResult(msg);
      emitToast(msg, res.can_resume ? 'success' : 'error');
    },
    onError: (err) => {
      const msg = err instanceof Error ? err.message : String(err);
      setBudgetResult(`Từ chối tiếp tục: ${msg}`);
      emitToast(msg, 'error');
    },
  });

  const constraints = privacyQuery.data?.constraints;
  const dependsOn = depsQuery.data?.depends_on ?? [];

  return (
    <div
      className="rounded-md border border-border p-3 space-y-4 bg-muted/10"
      data-testid="work-item-governance-panel"
    >
      <div className="flex items-center justify-between gap-2 flex-wrap">
        <div className="text-sm font-semibold">Bảo mật, Phụ thuộc & Ngân sách</div>
        <div className="flex items-center gap-1.5">
          <Badge variant={visibility === 'private' ? 'warning' : 'secondary'}>
            {visibility === 'private' ? 'Private ACL' : 'Workspace'}
          </Badge>
          <Badge variant={trustTier === 'low_trust' ? 'destructive' : 'outline'}>
            {trustTier === 'low_trust' ? 'Low-Trust' : 'Standard Trust'}
          </Badge>
        </div>
      </div>

      {/* #2 Privacy & #3 Low-Trust */}
      <div className="grid grid-cols-1 sm:grid-cols-3 gap-2 items-end">
        <div className="space-y-1">
          <Label htmlFor="wi-visibility" className="text-xs">
            Phạm vi hiển thị (#2)
          </Label>
          <select
            id="wi-visibility"
            value={visibility}
            onChange={(e) =>
              setVisibility(e.target.value === 'private' ? 'private' : 'workspace')
            }
            className="flex h-9 w-full rounded-md border border-border bg-background px-2 text-xs"
          >
            <option value="workspace">workspace</option>
            <option value="private">private</option>
          </select>
        </div>
        <div className="space-y-1">
          <Label htmlFor="wi-trust-tier" className="text-xs">
            Mức tin cậy Agent (#3)
          </Label>
          <select
            id="wi-trust-tier"
            value={trustTier}
            onChange={(e) =>
              setTrustTier(e.target.value === 'low_trust' ? 'low_trust' : 'standard')
            }
            className="flex h-9 w-full rounded-md border border-border bg-background px-2 text-xs"
          >
            <option value="standard">standard</option>
            <option value="low_trust">low_trust</option>
          </select>
        </div>
        <div className="space-y-1">
          <Label htmlFor="wi-privacy-members" className="text-xs">
            Thành viên được phép (phẩy)
          </Label>
          <Input
            id="wi-privacy-members"
            className="h-9 text-xs"
            placeholder="usr_alice, usr_bob"
            value={memberInput}
            onChange={(e) => setMemberInput(e.target.value)}
          />
        </div>
      </div>
      <div className="flex items-center justify-between gap-2 flex-wrap">
        <div className="text-[11px] text-muted-foreground">
          {constraints && trustTier === 'low_trust'
            ? 'Ràng buộc Low-Trust đang bật: chặn cấp token GitHub, chặn push production, bắt buộc cổng phê duyệt.'
            : 'Mức tin cậy chuẩn: áp dụng chính sách mặc định của workspace.'}
        </div>
        <Button
          type="button"
          size="sm"
          variant="outline"
          disabled={savePrivacyMut.isPending}
          onClick={() => savePrivacyMut.mutate()}
        >
          {savePrivacyMut.isPending ? 'Đang lưu…' : 'Lưu quyền & tin cậy'}
        </Button>
      </div>

      {/* #7 Dependencies */}
      <div className="border-t border-border pt-3 space-y-2">
        <div className="text-xs font-semibold">Phụ thuộc Work Item (#7 Depends On)</div>
        <div className="flex gap-2">
          <Input
            aria-label="Depends on work item ID"
            className="h-8 text-xs"
            placeholder="Nhập ID work item phụ thuộc (VD: wi_abc123)"
            value={depInput}
            onChange={(e) => setDepInput(e.target.value)}
          />
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={!depInput.trim() || addDepMut.isPending}
            onClick={() => addDepMut.mutate()}
          >
            Thêm phụ thuộc
          </Button>
        </div>
        {depError ? (
          <p role="alert" className="text-xs text-destructive">
            {depError}
          </p>
        ) : null}
        {dependsOn.length === 0 ? (
          <p className="text-xs text-muted-foreground">Chưa có phụ thuộc nào.</p>
        ) : (
          <div className="flex flex-wrap gap-1.5">
            {dependsOn.map((depId) => (
              <span
                key={depId}
                className="inline-flex items-center gap-1 rounded-md border border-border bg-background px-2 py-0.5 text-xs font-mono"
              >
                {depId}
                <button
                  type="button"
                  aria-label={`Remove dependency ${depId}`}
                  className="text-destructive hover:underline ml-1"
                  onClick={() => removeDepMut.mutate(depId)}
                >
                  ×
                </button>
              </span>
            ))}
          </div>
        )}
      </div>

      {/* #9 Budget Resume */}
      <div className="border-t border-border pt-3 space-y-2">
        <div className="text-xs font-semibold">Tiếp tục sau khi nạp ngân sách (#9 Budget Resume)</div>
        <div className="flex flex-wrap items-end gap-2">
          <div className="space-y-1">
            <Label htmlFor="wi-spent-tenths" className="text-[11px]">
              Đã chi (tenths)
            </Label>
            <Input
              id="wi-spent-tenths"
              type="number"
              className="h-8 w-28 text-xs"
              value={spentTenths}
              onChange={(e) => setSpentTenths(e.target.value)}
            />
          </div>
          <div className="space-y-1">
            <Label htmlFor="wi-limit-tenths" className="text-[11px]">
              Hạn mức mới (tenths)
            </Label>
            <Input
              id="wi-limit-tenths"
              type="number"
              className="h-8 w-28 text-xs"
              value={newLimitTenths}
              onChange={(e) => setNewLimitTenths(e.target.value)}
            />
          </div>
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={budgetResumeMut.isPending}
            onClick={() => budgetResumeMut.mutate()}
          >
            {budgetResumeMut.isPending ? 'Đang kiểm tra…' : 'Resume ngân sách'}
          </Button>
        </div>
        {budgetResult ? (
          <p className="text-xs text-muted-foreground" data-testid="budget-resume-result">
            {budgetResult}
          </p>
        ) : null}
      </div>
    </div>
  );
}
