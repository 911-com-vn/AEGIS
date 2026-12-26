import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { claimBranch, listBranchClaims, releaseBranchClaim } from '~/api/ops_extras';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { emitToast } from '~/components/ToastHost';

export function BranchClaimsPanel() {
  const qc = useQueryClient();
  const claimsQuery = useQuery({
    queryKey: ['branch-claims'],
    queryFn: listBranchClaims,
    staleTime: 10_000,
    retry: false,
  });

  const [repo, setRepo] = useState('');
  const [branch, setBranch] = useState('');
  const [ownerRunId, setOwnerRunId] = useState('');
  const [error, setError] = useState<string | null>(null);

  const claimMut = useMutation({
    mutationFn: () =>
      claimBranch({
        repo: repo.trim(),
        branch: branch.trim(),
        owner_run_id: ownerRunId.trim(),
      }),
    onSuccess: (res) => {
      setError(null);
      setRepo('');
      setBranch('');
      setOwnerRunId('');
      void qc.invalidateQueries({ queryKey: ['branch-claims'] });
      emitToast(`Claimed ${res.item.repo}#${res.item.branch}`, 'success');
    },
    onError: (e: unknown) => {
      const msg = e instanceof Error ? e.message : String(e);
      setError(msg);
      emitToast(msg, 'error');
    },
  });

  const releaseMut = useMutation({
    mutationFn: (id: string) => releaseBranchClaim(id),
    onSuccess: () => {
      setError(null);
      void qc.invalidateQueries({ queryKey: ['branch-claims'] });
      emitToast('Branch claim released', 'success');
    },
    onError: (e: unknown) => {
      const msg = e instanceof Error ? e.message : String(e);
      setError(msg);
      emitToast(msg, 'error');
    },
  });

  const items = claimsQuery.data?.items ?? [];

  return (
    <section className="max-w-[720px] rounded-xl border border-border bg-card p-4 space-y-3">
      <div className="flex items-center justify-between gap-2 flex-wrap">
        <div>
          <h3 className="text-[15px] font-semibold">
            Branch Claims ({claimsQuery.data?.storage ?? '—'})
          </h3>
          <p className="text-xs text-muted-foreground">
            Prevent concurrent agent runs from colliding on the same repo branch (/api/v1/branch-claims).
          </p>
        </div>
        <Button size="sm" variant="ghost" onClick={() => void claimsQuery.refetch()}>
          Refresh
        </Button>
      </div>

      <form
        className="grid grid-cols-1 md:grid-cols-4 gap-2 items-center"
        onSubmit={(e) => {
          e.preventDefault();
          if (!repo.trim() || !branch.trim() || !ownerRunId.trim()) {
            setError('repo, branch, and owner_run_id are required');
            return;
          }
          claimMut.mutate();
        }}
      >
        <Input
          aria-label="Branch claim repo"
          placeholder="owner/repo"
          value={repo}
          onChange={(e) => setRepo(e.target.value)}
          className="h-8 text-xs font-mono"
        />
        <Input
          aria-label="Branch claim branch"
          placeholder="feat/my-branch"
          value={branch}
          onChange={(e) => setBranch(e.target.value)}
          className="h-8 text-xs font-mono"
        />
        <Input
          aria-label="Branch claim owner run ID"
          placeholder="run_…"
          value={ownerRunId}
          onChange={(e) => setOwnerRunId(e.target.value)}
          className="h-8 text-xs font-mono"
        />
        <Button type="submit" size="sm" disabled={claimMut.isPending}>
          Claim branch
        </Button>
      </form>

      {error ? (
        <p role="alert" className="text-xs text-destructive">
          {error}
        </p>
      ) : null}

      {claimsQuery.isLoading ? (
        <p className="text-xs text-muted-foreground">Loading branch claims…</p>
      ) : items.length === 0 ? (
        <p className="text-xs text-muted-foreground">No active branch claims.</p>
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full text-xs">
            <thead className="bg-muted/50 text-left">
              <tr>
                <th className="px-2 py-1.5">Repo</th>
                <th className="px-2 py-1.5">Branch</th>
                <th className="px-2 py-1.5">Owner Run</th>
                <th className="px-2 py-1.5 text-right">Action</th>
              </tr>
            </thead>
            <tbody>
              {items.map((c) => (
                <tr key={c.id} className="border-t">
                  <td className="px-2 py-1.5 font-mono">{c.repo}</td>
                  <td className="px-2 py-1.5 font-mono">{c.branch}</td>
                  <td className="px-2 py-1.5 font-mono">{c.owner_run_id}</td>
                  <td className="px-2 py-1.5 text-right">
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={releaseMut.isPending}
                      onClick={() => releaseMut.mutate(c.id)}
                    >
                      Release
                    </Button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}
