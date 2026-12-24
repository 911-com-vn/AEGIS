import { useEffect, useMemo, useState } from 'react';
import { NavLink, Outlet, Link, Navigate, useLocation, useNavigate } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { useAuthEmail, useToken, clearAuth } from '~/auth/useAuth';
import { getAttention } from '~/api/runs';
import { listNodes } from '~/api/nodes';
import { fuzzyScore, composedCommandScore, type CommandCandidate } from '~/lib/quick_open';
import { Button } from '~/components/ui/button';
import { ErrorBoundary } from '~/components/ErrorBoundary';
import { StatusBar } from '~/components/StatusBar';
import { ShortcutKeyCombo } from '~/components/ShortcutKeyCombo';
import { DynamicIsland } from '~/components/DynamicIsland';
import { ToastHost, type ToastItem } from '~/components/ToastHost';
import { ConfirmDialog } from '~/components/ConfirmDialog';
import { useStatusAnnouncement } from '~/hooks/useStatusAnnouncement';
import { useSidebarResize } from '~/hooks/useSidebarResize';
import { nextVimIndex } from '~/lib/wave_g_ui';

const NAV: CommandCandidate[] = [
  { to: '/admin/approvals', label: 'Approvals', category: 'screen', aliases: ['approve', 'risk', 'pending'] },
  { to: '/admin/runs', label: 'Runs', category: 'screen', aliases: ['dispatch', 'jobs', 'stream'] },
  { to: '/admin/factories', label: 'Factories', category: 'screen', aliases: ['metrics', 'improvements'] },
  { to: '/admin/principals', label: 'Principals', category: 'screen', aliases: ['users', 'agents', 'iam'] },
  { to: '/admin/workspaces', label: 'Workspaces', category: 'screen', aliases: ['apps', 'projects'] },
  { to: '/admin/nodes', label: 'Nodes', category: 'screen', aliases: ['workers', 'hosts', 'models'] },
  { to: '/admin/audit', label: 'Audit', category: 'screen', aliases: ['ledger', 'history', 'logs'] },
  { to: '/admin/system', label: 'System', category: 'screen', aliases: ['settings', 'pricing', 'telemetry', 'support'] },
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

function QuickOpenPalette({
  open,
  onClose,
  onNavigate,
}: {
  open: boolean;
  onClose: () => void;
  onNavigate?: (path: string, label: string) => void;
}) {
  const [query, setQuery] = useState('');
  const [activeIdx, setActiveIdx] = useState(0);
  const [recent, setRecent] = useState<string[]>([]);
  const navigate = useNavigate();
  const matches = useMemo(
    () =>
      NAV.map((n) => ({ ...n, score: composedCommandScore(query, n, recent) || fuzzyScore(query, n.label) }))
        .filter((n) => n.score > 0)
        .sort((a, b) => b.score - a.score),
    [query, recent],
  );
  useEffect(() => {
    setActiveIdx(0);
  }, [query, open]);
  if (!open) return null;
  const pick = (m: CommandCandidate) => {
    setRecent((prev) => [m.to, ...prev.filter((p) => p !== m.to)].slice(0, 6));
    navigate(m.to);
    onNavigate?.(m.to, m.label);
    setQuery('');
    onClose();
  };
  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-label="Quick open"
      tabIndex={-1}
      className="fixed inset-0 z-50 bg-black/40 flex items-start justify-center pt-24"
      onClick={onClose}
      onKeyDown={(e) => {
        if (e.key === 'Escape') {
          onClose();
          return;
        }
        const tag = (e.target as HTMLElement | null)?.tagName?.toUpperCase();
        if (tag === 'INPUT' || tag === 'TEXTAREA') return;
        const vimNext = nextVimIndex(e.key, activeIdx, matches.length);
        if (vimNext !== null) {
          e.preventDefault();
          setActiveIdx(vimNext);
        } else if (e.key === 'Enter' && matches[activeIdx]) {
          pick(matches[activeIdx]);
        }
      }}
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
            if (e.key === 'Escape') {
              onClose();
            } else if (e.key === 'ArrowDown') {
              e.preventDefault();
              setActiveIdx((i) => (matches.length ? (i + 1) % matches.length : 0));
            } else if (e.key === 'ArrowUp') {
              e.preventDefault();
              setActiveIdx((i) => (matches.length ? (i - 1 + matches.length) % matches.length : 0));
            } else if (e.key === 'Enter' && matches[activeIdx]) {
              pick(matches[activeIdx]);
            } else if (!query) {
              const vimNext = nextVimIndex(e.key, activeIdx, matches.length);
              if (vimNext !== null) {
                e.preventDefault();
                setActiveIdx(vimNext);
              }
            }
          }}
        />
        <div className="space-y-1">
          {matches.map((m, idx) => (
            <button
              key={m.to}
              type="button"
              className={`w-full flex items-center justify-between text-left rounded-md px-3 py-2 text-sm hover:bg-muted ${idx === activeIdx ? 'bg-muted font-medium' : ''}`}
              onMouseEnter={() => setActiveIdx(idx)}
              onClick={() => pick(m)}
            >
              <span className="flex items-center gap-2">
                <span className="inline-block w-4 text-center text-xs text-muted-foreground font-mono">
                  {m.label[0]}
                </span>
                <span>{m.label}</span>
              </span>
              <span className="text-[11px] font-mono text-muted-foreground">{m.to}</span>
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
  const [confirmSignOut, setConfirmSignOut] = useState(false);
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [isNarrow, setIsNarrow] = useState(() =>
    typeof window !== 'undefined' ? window.innerWidth < 960 : false,
  );
  const [toasts, setToasts] = useState<ToastItem[]>([]);
  const { announce, liveRegion } = useStatusAnnouncement();
  const { width: sidebarWidth, startResize } = useSidebarResize();

  const { data: attention, isError: attentionErr, refetch: refetchAttention } = useQuery({
    queryKey: ['attention'],
    queryFn: getAttention,
    enabled: Boolean(token),
    refetchInterval: 15_000,
    retry: false,
  });
  const totalAttention = attention?.counts?.total ?? 0;

  // F17-Δ23 #354: Update browser tab title with live attention count.
  useEffect(() => {
    document.title = totalAttention > 0 ? `(${totalAttention}) AEGIS Admin` : 'AEGIS Admin';
  }, [totalAttention]);

  // F17-Δ22 #497: Responsive narrow-window collapse (< 960px).
  useEffect(() => {
    const onResize = () => setIsNarrow(window.innerWidth < 960);
    window.addEventListener('resize', onResize);
    return () => window.removeEventListener('resize', onResize);
  }, []);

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
      {liveRegion}
      {isNarrow ? (
        <div className="h-10 border-b border-border px-3 flex items-center justify-between shrink-0">
          <Button size="sm" variant="ghost" onClick={() => setDrawerOpen((v) => !v)}>
            {drawerOpen ? 'Close menu' : 'Menu'}
          </Button>
          <span className="text-sm font-semibold">AEGIS Admin</span>
          <AttentionBadge count={totalAttention} />
        </div>
      ) : null}
      <div
        className="flex-1 grid min-h-0"
        style={{
          gridTemplateColumns: isNarrow ? 'minmax(0, 1fr)' : `${sidebarWidth}px 4px minmax(0, 1fr)`,
        }}
      >
        <aside
          className={`border-r border-border p-4 space-y-1 overflow-y-auto ${
            isNarrow && !drawerOpen ? 'hidden' : ''
          }`}
        >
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
              onClick={() => setConfirmSignOut(true)}
            >
              Sign out
            </Button>
          </div>
        </aside>
        {!isNarrow ? (
          <div
            role="separator"
            aria-orientation="vertical"
            aria-label="Resize sidebar"
            className="cursor-col-resize hover:bg-primary/30 transition-colors"
            onPointerDown={(e) => {
              e.preventDefault();
              startResize(e.clientX);
            }}
          />
        ) : null}
        <main className="p-4 min-w-0 overflow-y-auto">
          {attentionErr ? (
            <div
              role="alert"
              data-slot="server-recovery"
              className="mb-3 rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive flex items-center justify-between gap-2"
            >
              <span>Gateway connection lost while polling attention status.</span>
              <Button size="sm" variant="outline" onClick={() => void refetchAttention()}>
                Retry
              </Button>
            </div>
          ) : null}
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
      <ToastHost
        items={toasts}
        onDismiss={(id) => setToasts((prev) => prev.filter((t) => t.id !== id))}
      />
      <StatusBar attentionCount={totalAttention} route={location.pathname} online={!attentionErr} />
      <QuickOpenPalette
        open={quickOpen}
        onClose={() => setQuickOpen(false)}
        onNavigate={(_path, label) => {
          announce(`Navigated to ${label}`);
          setDrawerOpen(false);
        }}
      />
      <ConfirmDialog
        open={confirmSignOut}
        title="Sign out of AEGIS Admin?"
        description={
          activeRuns > 0
            ? `${activeRuns} run(s) are currently active on connected nodes. They will keep running in the background.`
            : 'Your current session token will be cleared from this browser tab.'
        }
        confirmLabel="Sign out"
        destructive
        onCancel={() => setConfirmSignOut(false)}
        onConfirm={() => {
          clearAuth();
          window.location.href = '/admin/login';
        }}
      />
    </div>
  );
}
