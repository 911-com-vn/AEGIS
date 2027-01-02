import { lazy, Suspense, type ReactNode } from 'react';
import { createBrowserRouter, RouterProvider, type RouteObject } from 'react-router-dom';
import { QueryClientProvider } from '@tanstack/react-query';
import { queryClient } from '~/lib/queryClient';
import { AuthProvider } from '~/auth/AuthProvider';
import { AppShell } from '~/components/AppShell';
import { ErrorBoundary } from '~/components/ErrorBoundary';
import Approvals from '~/screens/Approvals';
import Login from '~/screens/Login';
import LoginCallback from '~/screens/LoginCallback';
import NotFound from '~/screens/NotFound';

const ApprovalDetail = lazy(() => import('~/screens/ApprovalDetail'));
const Runs = lazy(() => import('~/screens/Runs'));
const RunDetail = lazy(() => import('~/screens/RunDetail'));
const Principals = lazy(() => import('~/screens/Principals'));
const Workspaces = lazy(() => import('~/screens/Workspaces'));
const Nodes = lazy(() => import('~/screens/Nodes'));
const Audit = lazy(() => import('~/screens/Audit'));
const Incidents = lazy(() => import('~/screens/Incidents'));
const System = lazy(() => import('~/screens/System'));
const Knowledge = lazy(() => import('~/screens/Knowledge'));
const Automations = lazy(() => import('~/screens/Automations'));
const FactoryMetrics = lazy(() => import('~/screens/FactoryMetrics'));
const FactoryImprovements = lazy(() => import('~/screens/FactoryImprovements'));
const WorkspaceApps = lazy(() => import('~/screens/WorkspaceApps'));
const Factories = lazy(() => import('~/screens/Factories'));
const FactoryDetail = lazy(() => import('~/screens/FactoryDetail'));
const AgentChat = lazy(() => import('~/screens/AgentChat'));
const OrgChart = lazy(() => import('~/screens/OrgChart'));

function lazyPage(node: ReactNode) {
  return (
    <Suspense fallback={<div className="p-6 text-sm opacity-70">Loading…</div>}>
      {node}
    </Suspense>
  );
}

export const appRoutes: RouteObject[] = [
  { path: '/admin/login', element: <Login /> },
  { path: '/admin/login/callback', element: <LoginCallback /> },
  { path: '/admin/login/silent', element: <LoginCallback /> },
  {
    path: '/admin',
    element: <AppShell />,
    errorElement: <NotFound />,
    children: [
      { index: true, element: <Approvals /> },
      { path: 'approvals', element: <Approvals /> },
      { path: 'approvals/:id', element: lazyPage(<ApprovalDetail />) },
      { path: 'runs', element: lazyPage(<Runs />) },
      { path: 'runs/:id', element: lazyPage(<RunDetail />) },
      { path: 'principals', element: lazyPage(<Principals />) },
      { path: 'workspaces', element: lazyPage(<Workspaces />) },
      { path: 'nodes', element: lazyPage(<Nodes />) },
      { path: 'audit', element: lazyPage(<Audit />) },
      { path: 'incidents', element: lazyPage(<Incidents />) },
      { path: 'system', element: lazyPage(<System />) },
      { path: 'knowledge', element: lazyPage(<Knowledge />) },
      { path: 'automations', element: lazyPage(<Automations />) },
      { path: 'factories', element: lazyPage(<Factories />) },
      { path: 'factories/:id', element: lazyPage(<FactoryDetail />) },
      { path: 'factories/:id/metrics', element: lazyPage(<FactoryMetrics />) },
      { path: 'factories/:id/improvements', element: lazyPage(<FactoryImprovements />) },
      { path: 'chat', element: lazyPage(<AgentChat />) },
      { path: 'org', element: lazyPage(<OrgChart />) },
      { path: 'workspaces/:id/apps', element: lazyPage(<WorkspaceApps />) },
      { path: '*', element: <NotFound /> },
    ],
  },
  { path: '*', element: <NotFound /> },
];

const router = createBrowserRouter(appRoutes);

export default function App() {
  return (
    <ErrorBoundary fallbackTitle="AEGIS Admin Console crashed">
      <QueryClientProvider client={queryClient}>
        <AuthProvider>
          <RouterProvider router={router} />
        </AuthProvider>
      </QueryClientProvider>
    </ErrorBoundary>
  );
}
