import { useEffect, useMemo, useState } from 'react';
import { NavLink, Outlet, Link, Navigate, useLocation, useNavigate } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { useAuthEmail, useToken, clearAuth } from '~/auth/useAuth';
import { getAttention } from '~/api/runs';
import { listNodes } from '~/api/nodes';
import { fuzzyScore } from '~/lib/quick_open';
import { Button } from '~/components/ui/button';
import { ErrorBoundary } from '~/components/ErrorBoundary';
import { StatusBar } from '~/components/StatusBar';
import { ShortcutKeyCombo } from '~/components/ShortcutKeyCombo';
import { DynamicIsland } from '~/components/DynamicIsland';

const NAV: { to: string; label: string }[] = [
  { to: '/admin/approvals', label: 'Approvals' },
  { to: '/admin/runs', label: 'Runs' },
  { to: '/admin/factories', label: 'Factories' },
  { to: '/admin/principals', label: 'Principals' },
  { to: '/admin/workspaces', label: 'Workspaces' },
  { to: '/admin/nodes', label: 'Nodes' },
  { to: '/admin/audit', label: 'Audit' },
  { to: '/admin/system', label: 'System' },
];

function AttentionBadge({ count }: { count: number }) {
  if (count <= 0) return null;
  return (
    <span
      className="rounded-full bg-destructive text-destructive-foreground text-xs px-2 py-0.5"
      title="Pending approvals & failed runs"
    >
      {count}
    </span>
  );
}

function QuickOpenPalette({ open, onClose }: { open: boolean; onClose: () => void }) {
  const [query, setQuery] = useState('');
  const navigate = useNavigate();
  const matches = useMemo(
    () =>
      NAV.map((n) => ({ ...n, score: fuzzyScore(query, n.label) }))
        .filter((n) => n.score > 0)
        .sort((a, b) => b.score - a.score),
    [query],
  );
  if (!open) return null;
  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-label="Quick open"
      className="fixed inset-0 z-50 bg-black/40 flex items-start justify-center pt-24"
      onClick={onClose}
    >
      <div
        className="w-full max-w-md rounded-lg border border-border bg-background shadow-lg p-3 space-y-2"
        onClick={(e) => e.stopPropagation()}
      >
        <input
          autoFocus
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          placeholder="Jump to screen… (Esc to close)"
          className="w-full rounded-md border border-input bg-background px-3 py-2 text-sm"
          onKeyDown={(e) => {
            if (e.key === 'Escape') onClose();
            if (e.key === 'Enter' && matches[0]) {
              navigate(matches[0].to);
              setQuery('');
              onClose();
            }
          }}
        />
        <div className="space-y-1">
          {matches.map((m) => (
            <button
              key={m.to}
              type="button"
              className="w-full text-left rounded-md px-3 py-2 text-sm hover:bg-muted"
              onClick={() => {
                navigate(m.to);
                setQuery('');
                onClose();
              }}
            >
              {m.label}
            </button>
          ))}
        </div>
      </div>
    </div>
  );
}

export function AppShell() {
  const token = useToken();
  const location = useLocation();

  if (!token) {
    return (
      <Navigate
        to="/admin/login"
        state={{ from: location.pathname + location.search }}
        replace
      />
    );
  }

  return <AuthenticatedShell token={token} />;
}

function AuthenticatedShell({ token }: { token: string }) {
  const email = useAuthEmail();
  const location = useLocation();
  const navigate = useNavigate();
  const [quickOpen, setQuickOpen] = useState(false);

  const { data: attention } = useQuery({
    queryKey: ['attention'],
    queryFn: getAttention,
    enabled: Boolean(token),
    refetchInterval: 15_000,
    retry: false,
  });
  const totalAttention = attention?.counts?.total ?? 0;

  const { data: nodesData } = useQuery({
    queryKey: ['nodes'],
    queryFn: listNodes,
    enabled: Boolean(token),
    refetchInterval: 10_000,
    retry: false,
  });
  const activeRuns = (nodesData?.items ?? []).reduce((sum, n) => sum + (n.active_runs ?? 0), 0);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        setQuickOpen((v) => !v);
      } else if (e.key === 'Escape') {
        setQuickOpen(false);
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  return (
    <div className="h-screen overflow-hidden flex flex-col" style={{ backgroundColor: 'var(--shell-frame)' }}>
      <div className="flex-1 grid grid-cols-[14rem_1fr] min-h-0">
        <aside className="border-r border-border p-4 space-y-1 overflow-y-auto">
          <Link to="/admin/approvals" className="flex items-center justify-between text-lg font-semibold mb-4">
            <span>AEGIS Admin</span>
            <AttentionBadge count={totalAttention} />
          </Link>
          <button
            type="button"
            onClick={() => setQuickOpen(true)}
            className="w-full flex items-center justify-between rounded-md border border-border bg-background px-3 py-1.5 text-xs text-muted-foreground hover:bg-muted mb-2 aegis-pressable"
          >
            <span>Quick open…</span>
            <ShortcutKeyCombo keys={['Mod', 'K']} />
          </button>
          {NAV.map((n) => (
            <NavLink
              key={n.to}
              to={n.to}
              className={({ isActive }) =>
                `block rounded-md px-3 py-2 text-sm hover:bg-muted ${isActive ? 'bg-muted font-medium' : ''}`
              }
            >
              {n.label}
            </NavLink>
          ))}
          <div className="pt-4 mt-4 border-t border-border space-y-2">
            <div className="text-xs text-muted-foreground truncate">{email ?? 'Signed in'}</div>
            <Button
              size="sm"
              variant="outline"
              className="w-full"
              onClick={() => {
                clearAuth();
                window.location.href = '/admin/login';
              }}
            >
              Sign out
            </Button>
          </div>
        </aside>
        <main className="p-4 min-w-0 overflow-y-auto">
          <div
            className="min-h-full border border-border bg-background p-6"
            style={{ borderRadius: 'var(--shell-card-radius)' }}
          >
            <ErrorBoundary fallbackTitle="This view encountered an error">
              <Outlet />
            </ErrorBoundary>
          </div>
        </main>
      </div>
      <DynamicIsland activeRuns={activeRuns} onClick={() => navigate('/admin/runs')} />
      <StatusBar attentionCount={totalAttention} route={location.pathname} online />
      <QuickOpenPalette open={quickOpen} onClose={() => setQuickOpen(false)} />
    </div>
  );
}
