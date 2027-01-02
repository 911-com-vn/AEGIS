import { useEffect, useMemo, useRef, useState } from 'react';
import { NavLink, Outlet, Link, Navigate, useLocation, useNavigate } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { useAuthEmail, useToken, clearAuth } from '~/auth/useAuth';
import { getAttention } from '~/api/runs';
import { listNodes } from '~/api/nodes';
import { searchWorkspace, type SearchHit } from '~/api/search_inbox';
import { updatePresence } from '~/api/system';
import { fuzzyScore, composedCommandScore, type CommandCandidate } from '~/lib/quick_open';
import { Button } from '~/components/ui/button';
import { ErrorBoundary } from '~/components/ErrorBoundary';
import { StatusBar } from '~/components/StatusBar';
import { ShortcutKeyCombo } from '~/components/ShortcutKeyCombo';
import { DynamicIsland } from '~/components/DynamicIsland';
import { ToastHost, subscribeToasts, type ToastItem } from '~/components/ToastHost';
import { MobileBottomNav } from '~/components/MobileBottomNav';
import { ConfirmDialog } from '~/components/ConfirmDialog';
import { AnomalyBanner } from '~/components/AnomalyBanner';
import { useStatusAnnouncement } from '~/hooks/useStatusAnnouncement';
import { useSidebarResize } from '~/hooks/useSidebarResize';
import { nextVimIndex } from '~/lib/wave_g_ui';
import { nextModalMountState } from '~/lib/ui_ux_wave_b';
import { nextRovingTabIndex } from '~/lib/wave_o_ui';
import { resolveAttentionIconState } from '~/lib/wave_n_helpers';
import { type IslandCandidate } from '~/lib/sync_wave_m';
import { createChunkedStore } from '~/store/chunked';
import { t, type Locale } from '~/i18n/messages';

const NAV: Array<CommandCandidate & { i18nKey: string }> = [
  { to: '/admin/approvals', label: 'Approvals', i18nKey: 'nav.approvals', category: 'screen', aliases: ['approve', 'risk', 'pending'] },
  { to: '/admin/runs', label: 'Runs', i18nKey: 'nav.runs', category: 'screen', aliases: ['dispatch', 'jobs', 'stream'] },
  { to: '/admin/factories', label: 'Factories', i18nKey: 'nav.factories', category: 'screen', aliases: ['metrics', 'improvements'] },
  { to: '/admin/chat', label: 'Agent Chat', i18nKey: 'nav.chat', category: 'screen', aliases: ['foreman', 'conversation', 'handoff'] },
  { to: '/admin/automations', label: 'Automations', i18nKey: 'nav.automations', category: 'screen', aliases: ['cron', 'schedule', 'triggers'] },
  { to: '/admin/knowledge', label: 'Knowledge', i18nKey: 'nav.knowledge', category: 'screen', aliases: ['wiki', 'grounding', 'memory'] },
  { to: '/admin/principals', label: 'Principals', i18nKey: 'nav.principals', category: 'screen', aliases: ['users', 'agents', 'iam'] },
  { to: '/admin/org', label: 'Org Chart', i18nKey: 'nav.org', category: 'screen', aliases: ['hierarchy', 'teams', 'reports', 'organization'] },
  { to: '/admin/workspaces', label: 'Workspaces', i18nKey: 'nav.workspaces', category: 'screen', aliases: ['apps', 'projects'] },
  { to: '/admin/nodes', label: 'Nodes', i18nKey: 'nav.nodes', category: 'screen', aliases: ['workers', 'hosts', 'models'] },
  { to: '/admin/incidents', label: 'Incidents', i18nKey: 'nav.incidents', category: 'screen', aliases: ['rca', 'alerts', 'anomalies', 'outage'] },
  { to: '/admin/audit', label: 'Audit', i18nKey: 'nav.audit', category: 'screen', aliases: ['ledger', 'history', 'logs'] },
  { to: '/admin/system', label: 'System', i18nKey: 'nav.system', category: 'screen', aliases: ['settings', 'pricing', 'telemetry', 'support'] },
];

const shellStore = createChunkedStore<{
  attentionCount: number;
  activeRuns: number;
  online: boolean;
  locale: Locale;
}>({
  attentionCount: 0,
  activeRuns: 0,
  online: true,
  locale: 'en',
});

function readStoredLocale(): Locale {
  try {
    return window.localStorage.getItem('aegis:locale') === 'vi' ? 'vi' : 'en';
  } catch {
    return 'en';
  }
}

const FOCUSABLE_SELECTOR =
  'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

function getFocusableElements(container: HTMLElement | null): HTMLElement[] {
  if (!container) return [];
  return Array.from(container.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR)).filter(
    (el) => !el.hasAttribute('disabled') && el.getAttribute('aria-hidden') !== 'true',
  );
}

function readIsNarrow(): boolean {
  if (typeof window === 'undefined') return false;
  if (typeof window.matchMedia === 'function') {
    return window.matchMedia('(max-width: 959px)').matches;
  }
  return window.innerWidth < 960;
}

function AttentionBadge({ count, locale = 'en' }: { count: number; locale?: Locale }) {
  if (count <= 0) return null;
  return (
    <span
      className="rounded-full bg-destructive text-destructive-foreground text-xs px-2 py-0.5 whitespace-nowrap"
      title={t(locale, 'shell.attention_badge_title')}
      aria-label={`${count} pending approvals and failed runs`}
    >
      {count}
      <span className="sr-only"> pending approvals and failed runs</span>
    </span>
  );
}

function QuickOpenPalette({
  open,
  visible = true,
  locale = 'en',
  onClose,
  onNavigate,
}: {
  open: boolean;
  visible?: boolean;
  locale?: Locale;
  onClose: () => void;
  onNavigate?: (path: string, label: string) => void;
}) {
  const [query, setQuery] = useState('');
  const [activeIdx, setActiveIdx] = useState(0);
  const [recent, setRecent] = useState<string[]>([]);
  const [searchHits, setSearchHits] = useState<SearchHit[]>([]);
  const [searching, setSearching] = useState(false);
  const navigate = useNavigate();
  const dialogRef = useRef<HTMLDivElement>(null);
  const inputRef = useRef<HTMLInputElement>(null);
  const previousFocusRef = useRef<HTMLElement | null>(null);
  const wasOpenRef = useRef(false);
  const isOpen = open && visible;

  useEffect(() => {
    const wasOpen = wasOpenRef.current;
    wasOpenRef.current = isOpen;
    if (isOpen && !wasOpen) {
      previousFocusRef.current = document.activeElement as HTMLElement | null;
      inputRef.current?.focus();
    } else if (!isOpen && wasOpen) {
      if (previousFocusRef.current?.isConnected) {
        previousFocusRef.current.focus();
      }
      previousFocusRef.current = null;
    }
  }, [isOpen]);

  useEffect(() => {
    return () => {
      if (wasOpenRef.current && previousFocusRef.current?.isConnected) {
        previousFocusRef.current.focus();
        previousFocusRef.current = null;
        wasOpenRef.current = false;
      }
    };
  }, []);

  useEffect(() => {
    const q = query.trim();
    if (!open || q.length < 2) {
      setSearchHits([]);
      setSearching(false);
      return;
    }
    let cancelled = false;
    setSearching(true);
    const timer = window.setTimeout(() => {
      searchWorkspace(q)
        .then((res) => {
          if (!cancelled) setSearchHits(res.items ?? []);
        })
        .catch(() => {
          if (!cancelled) setSearchHits([]);
        })
        .finally(() => {
          if (!cancelled) setSearching(false);
        });
    }, 180);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [query, open]);
  const matches = useMemo(
    () =>
      NAV.map((n) => {
        const localizedLabel = t(locale, n.i18nKey);
        const candidate: CommandCandidate = {
          ...n,
          label: localizedLabel,
          aliases: [...(n.aliases ?? []), n.label],
        };
        return {
          ...n,
          localizedLabel,
          score: composedCommandScore(query, candidate, recent) || fuzzyScore(query, localizedLabel),
        };
      })
        .filter((n) => n.score > 0)
        .sort((a, b) => b.score - a.score),
    [query, recent, locale],
  );
  useEffect(() => {
    setActiveIdx(0);
  }, [query, open]);
  if (!isOpen) return null;
  const pick = (m: (typeof matches)[number]) => {
    setRecent((prev) => [m.to, ...prev.filter((p) => p !== m.to)].slice(0, 6));
    navigate(m.to);
    onNavigate?.(m.to, m.localizedLabel);
    setQuery('');
    onClose();
  };
  return (
    <div
      ref={dialogRef}
      role="dialog"
      aria-modal="true"
      aria-label={t(locale, 'quick_open.aria_label')}
      tabIndex={-1}
      className="fixed inset-0 z-50 bg-black/40 flex items-start justify-center pt-24"
      onClick={onClose}
      onKeyDown={(e) => {
        if (e.key === 'Escape') {
          onClose();
          return;
        }
        if (e.key === 'Tab') {
          const focusables = getFocusableElements(dialogRef.current);
          e.preventDefault();
          if (focusables.length === 0) {
            dialogRef.current?.focus();
          } else if (focusables.length === 1) {
            focusables[0].focus();
          } else {
            const active = document.activeElement as HTMLElement | null;
            const idx = active ? focusables.indexOf(active) : -1;
            if (e.shiftKey) {
              const prev = idx <= 0 ? focusables[focusables.length - 1] : focusables[idx - 1];
              prev.focus();
            } else {
              const next = idx === -1 || idx >= focusables.length - 1 ? focusables[0] : focusables[idx + 1];
              next.focus();
            }
          }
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
          ref={inputRef}
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          placeholder={t(locale, 'quick_open.placeholder')}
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
              if (e.nativeEvent.isComposing || e.keyCode === 229) return;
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
              className={`w-full flex items-center justify-between text-left rounded-md px-3 py-2 text-sm hover:bg-muted transition-colors duration-150 ${idx === activeIdx ? 'bg-muted font-medium' : ''}`}
              onMouseEnter={() => setActiveIdx(idx)}
              onClick={() => pick(m)}
            >
              <span className="flex items-center gap-2">
                <span className="inline-block w-4 text-center text-xs text-muted-foreground font-mono">
                  {m.localizedLabel[0]}
                </span>
                <span>{m.localizedLabel}</span>
              </span>
              <span className="text-xs font-mono text-muted-foreground">{m.to}</span>
            </button>
          ))}
        </div>
        {query.trim().length >= 2 ? (
          <div className="border-t border-border pt-2 space-y-1" data-testid="quick-open-search-hits">
            <div className="text-xs font-medium text-muted-foreground px-1">
              {searching
                ? t(locale, 'quick_open.searching')
                : `${t(locale, 'quick_open.results_prefix')} (${searchHits.length})`}
            </div>
            {!searching && searchHits.length === 0 ? (
              <div className="px-2 py-1 text-xs text-muted-foreground">
                {t(locale, 'quick_open.empty')}
              </div>
            ) : (
              searchHits.slice(0, 8).map((hit) => (
                <button
                  key={`${hit.kind}-${hit.id}`}
                  type="button"
                  className="w-full flex items-center justify-between text-left rounded-md px-3 py-1.5 text-xs hover:bg-muted transition-colors duration-150"
                  onClick={() => {
                    navigate(hit.href);
                    onNavigate?.(hit.href, hit.title);
                    setQuery('');
                    onClose();
                  }}
                >
                  <span className="truncate pr-2">
                    <span className="inline-block mr-1.5 rounded bg-muted px-1 py-0.5 font-mono text-xs whitespace-nowrap">
                      {hit.kind}
                    </span>
                    <span className="font-medium">{hit.title}</span>
                  </span>
                  <span className="text-xs font-mono text-muted-foreground shrink-0">
                    {hit.workspace_id}
                  </span>
                </button>
              ))
            )}
          </div>
        ) : null}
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
  const [quickEverOpened, setQuickEverOpened] = useState(false);
  const [confirmSignOut, setConfirmSignOut] = useState(false);
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [locale, setLocale] = useState<Locale>(() => readStoredLocale());
  const [isNarrow, setIsNarrow] = useState(() => readIsNarrow());
  const [toasts, setToasts] = useState<ToastItem[]>([]);
  const navRef = useRef<HTMLElement>(null);
  const { announce, liveRegion } = useStatusAnnouncement();
  const { width: sidebarWidth, startResize } = useSidebarResize();

  useEffect(() => {
    return subscribeToasts((toast) => {
      setToasts((prev) => [...prev, toast].slice(-4));
    });
  }, []);

  useEffect(() => {
    const onLocale = () => {
      const next = readStoredLocale();
      setLocale(next);
      shellStore.set('locale', next);
    };
    window.addEventListener('aegis:locale', onLocale);
    window.addEventListener('storage', onLocale);
    return () => {
      window.removeEventListener('aegis:locale', onLocale);
      window.removeEventListener('storage', onLocale);
    };
  }, []);

  const { data: attention, isError: attentionErr, refetch: refetchAttention } = useQuery({
    queryKey: ['attention'],
    queryFn: getAttention,
    enabled: Boolean(token),
    refetchInterval: 15_000,
    retry: false,
  });
  const totalAttention = attention?.counts?.total ?? 0;
  const failedRunsCount = attention?.counts?.failed_runs ?? 0;
  const pendingApprovalsCount = attention?.counts?.approvals ?? 0;
  const alertsCount = attention?.counts?.alerts ?? 0;

  const { data: nodesData } = useQuery({
    queryKey: ['nodes'],
    queryFn: listNodes,
    enabled: Boolean(token),
    refetchInterval: 10_000,
    retry: false,
  });
  const activeRuns = (nodesData?.items ?? []).reduce((sum, n) => sum + (n.active_runs ?? 0), 0);

  const attentionIconState = resolveAttentionIconState({
    errors: failedRunsCount,
    approvals: pendingApprovalsCount + alertsCount,
    activeRuns,
  });

  useEffect(() => {
    shellStore.set('attentionCount', totalAttention);
    shellStore.set('activeRuns', activeRuns);
    shellStore.set('online', !attentionErr);
  }, [totalAttention, activeRuns, attentionErr]);

  // F17-Δ23 #354 & #358: Update browser tab title with live attention count & icon state.
  useEffect(() => {
    const prefix =
      attentionIconState === 'error'
        ? `[!${totalAttention}] `
        : totalAttention > 0
          ? `(${totalAttention}) `
          : '';
    document.title = `${prefix}AEGIS Admin`;
  }, [totalAttention, attentionIconState]);

  // F17-Δ23 #374: Operator presence heartbeat (online/away).
  useEffect(() => {
    if (!token) return;
    const sendPresence = (state: 'online' | 'away') => {
      try {
        void Promise.resolve(
          updatePresence({
            state,
            client_kind: 'admin-console',
          }),
        ).catch(() => {});
      } catch {
        // ignore if unavailable in offline tests
      }
    };
    sendPresence(document.visibilityState === 'hidden' ? 'away' : 'online');
    const onVis = () => sendPresence(document.visibilityState === 'hidden' ? 'away' : 'online');
    document.addEventListener('visibilitychange', onVis);
    const timer = window.setInterval(() => {
      if (document.visibilityState === 'visible') sendPresence('online');
    }, 30_000);
    return () => {
      document.removeEventListener('visibilitychange', onVis);
      window.clearInterval(timer);
    };
  }, [token]);

  // F17-Δ22 #497: Responsive narrow-window collapse (< 960px).
  useEffect(() => {
    if (typeof window === 'undefined') return;
    if (typeof window.matchMedia === 'function') {
      const mql = window.matchMedia('(max-width: 959px)');
      setIsNarrow(mql.matches);
      const onChange = (e: MediaQueryListEvent) => setIsNarrow(e.matches);
      if (typeof mql.addEventListener === 'function') {
        mql.addEventListener('change', onChange);
        return () => mql.removeEventListener('change', onChange);
      }
      mql.addListener(onChange);
      return () => mql.removeListener(onChange);
    }
    const onResize = () => setIsNarrow(window.innerWidth < 960);
    window.addEventListener('resize', onResize);
    return () => window.removeEventListener('resize', onResize);
  }, []);

  useEffect(() => {
    if (quickOpen) setQuickEverOpened(true);
  }, [quickOpen]);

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

  const islandCandidates: IslandCandidate[] = [];
  if (failedRunsCount > 0) {
    islandCandidates.push({ id: 'err', priority: 'error', label: `${failedRunsCount} failed run(s)` });
  }
  if (pendingApprovalsCount > 0) {
    islandCandidates.push({ id: 'apr', priority: 'approval', label: `${pendingApprovalsCount} approval(s) pending` });
  }
  if (activeRuns > 0) {
    islandCandidates.push({ id: 'run', priority: 'running', label: `${activeRuns} run(s) active` });
  }
  const quickMount = nextModalMountState(quickEverOpened, quickOpen);

  return (
    <div className="h-screen overflow-hidden flex flex-col" style={{ backgroundColor: 'var(--shell-frame)' }}>
      {liveRegion}
      {isNarrow ? (
        <div className="h-10 border-b border-border px-3 flex items-center justify-between shrink-0">
          <Button size="sm" variant="ghost" onClick={() => setDrawerOpen((v) => !v)}>
            {drawerOpen ? t(locale, 'shell.close_menu') : t(locale, 'shell.menu')}
          </Button>
          <span className="text-sm font-semibold">AEGIS Admin</span>
          <AttentionBadge count={totalAttention} locale={locale} />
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
            <AttentionBadge count={totalAttention} locale={locale} />
          </Link>
          <button
            type="button"
            onClick={() => setQuickOpen(true)}
            className="w-full flex items-center justify-between rounded-md border border-border bg-background px-3 py-1.5 text-xs text-muted-foreground hover:bg-muted transition-colors duration-150 mb-2 aegis-pressable"
          >
            <span>{t(locale, 'shell.quick_open')}</span>
            <ShortcutKeyCombo keys={['Mod', 'K']} />
          </button>
          <nav
            ref={navRef}
            aria-label={t(locale, 'shell.primary_nav')}
            className="space-y-1"
            onKeyDown={(e) => {
              if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(e.key)) return;
              const links = Array.from(navRef.current?.querySelectorAll('a') ?? []);
              const cur = links.indexOf(document.activeElement as HTMLAnchorElement);
              if (cur < 0 || links.length === 0) return;
              e.preventDefault();
              const next = nextRovingTabIndex(cur, links.length, e.key);
              links[next]?.focus();
            }}
          >
            {NAV.map((n) => (
              <NavLink
                key={n.to}
                to={n.to}
                className={({ isActive }) =>
                  `block rounded-md px-3 py-2 text-sm hover:bg-muted transition-colors duration-150 ${isActive ? 'bg-muted font-medium' : ''}`
                }
              >
                {t(locale, n.i18nKey)}
              </NavLink>
            ))}
          </nav>
          <div className="pt-4 mt-4 border-t border-border space-y-2">
            <div className="text-xs text-muted-foreground truncate">{email ?? t(locale, 'shell.signed_in')}</div>
            <Button
              size="sm"
              variant="outline"
              className="w-full"
              onClick={() => setConfirmSignOut(true)}
            >
              {t(locale, 'shell.sign_out')}
            </Button>
          </div>
        </aside>
        {!isNarrow ? (
          <div
            role="separator"
            aria-orientation="vertical"
            aria-label={t(locale, 'shell.resize_sidebar')}
            className="cursor-col-resize hover:bg-primary/30 transition-colors"
            onPointerDown={(e) => {
              e.preventDefault();
              startResize(e.clientX);
            }}
          />
        ) : null}
        <main className="p-4 pb-20 md:pb-4 min-w-0 overflow-y-auto">
          {attentionErr ? (
            <div
              role="alert"
              data-slot="server-recovery"
              className="mb-3 rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive flex items-center justify-between gap-2"
            >
              <span>{t(locale, 'shell.attention_lost')}</span>
              <Button size="sm" variant="outline" onClick={() => void refetchAttention()}>
                {t(locale, 'shell.retry')}
              </Button>
            </div>
          ) : null}
          <div
            className="min-h-full border border-border bg-background p-6"
            style={{ borderRadius: 'var(--shell-card-radius)' }}
          >
            <ErrorBoundary fallbackTitle={t(locale, 'shell.error_fallback')}>
              <AnomalyBanner />
              <Outlet />
            </ErrorBoundary>
          </div>
        </main>
      </div>
      <DynamicIsland
        activeRuns={activeRuns}
        candidates={islandCandidates}
        onClick={() => navigate(failedRunsCount > 0 || activeRuns > 0 ? '/admin/runs' : '/admin/approvals')}
      />
      <ToastHost
        items={toasts}
        promotedOverModal={quickOpen || confirmSignOut}
        onDismiss={(id) => setToasts((prev) => prev.filter((t) => t.id !== id))}
      />
      <StatusBar attentionCount={totalAttention} route={location.pathname} online={!attentionErr} locale={locale} />
      {quickMount.mounted ? (
        <QuickOpenPalette
          open={quickOpen}
          visible={quickMount.visible}
          locale={locale}
          onClose={() => setQuickOpen(false)}
          onNavigate={(_path, label) => {
            announce(`Navigated to ${label}`);
            setDrawerOpen(false);
          }}
        />
      ) : null}
      <ConfirmDialog
        open={confirmSignOut}
        title={t(locale, 'shell.sign_out.title')}
        description={
          activeRuns > 0
            ? `${activeRuns} ${t(locale, 'shell.sign_out.desc_active')}`
            : t(locale, 'shell.sign_out.desc_idle')
        }
        confirmLabel={t(locale, 'shell.sign_out')}
        cancelLabel={t(locale, 'shell.cancel')}
        destructive
        onCancel={() => setConfirmSignOut(false)}
        onConfirm={() => {
          clearAuth();
          window.location.href = '/admin/login';
        }}
      />
      <MobileBottomNav />
    </div>
  );
}
