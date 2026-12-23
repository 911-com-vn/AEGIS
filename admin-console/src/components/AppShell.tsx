import { NavLink, Outlet, Link, Navigate, useLocation } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { useAuthEmail, useToken, clearAuth } from '~/auth/useAuth';
import { getAttention } from '~/api/runs';
import { Button } from '~/components/ui/button';

const NAV: { to: string; label: string }[] = [
  { to: '/admin/approvals', label: 'Approvals' },
  { to: '/admin/runs', label: 'Runs' },
  { to: '/admin/factories', label: 'Factories' },
  { to: '/admin/principals', label: 'Principals' },
  { to: '/admin/workspaces', label: 'Workspaces' },
  { to: '/admin/nodes', label: 'Nodes' },
  { to: '/admin/audit', label: 'Audit' },
];

function AttentionBadge({ token }: { token: string }) {
  const { data: attention } = useQuery({
    queryKey: ['attention'],
    queryFn: getAttention,
    enabled: Boolean(token),
    refetchInterval: 15_000,
    retry: false,
  });
  const totalAttention = attention?.counts?.total ?? 0;
  if (totalAttention <= 0) return null;
  return (
    <span
      className="rounded-full bg-destructive text-destructive-foreground text-xs px-2 py-0.5"
      title="Pending approvals & failed runs"
    >
      {totalAttention}
    </span>
  );
}

export function AppShell() {
  const token = useToken();
  const email = useAuthEmail();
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

  return (
    <div className="min-h-screen grid grid-cols-[14rem_1fr]">
      <aside className="border-r border-border p-4 space-y-1 bg-muted/30">
        <Link to="/admin/approvals" className="flex items-center justify-between text-lg font-semibold mb-4">
          <span>AEGIS Admin</span>
          <AttentionBadge token={token} />
        </Link>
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
      <main className="p-6">
        <Outlet />
      </main>
    </div>
  );
}
