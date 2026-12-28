import { createBrowserRouter, RouterProvider, type RouteObject } from 'react-router-dom';
import { QueryClientProvider } from '@tanstack/react-query';
import { queryClient } from '~/lib/queryClient';
import { AuthProvider } from '~/auth/AuthProvider';
import { AppShell } from '~/components/AppShell';
import { ErrorBoundary } from '~/components/ErrorBoundary';
import Approvals from '~/screens/Approvals';
import ApprovalDetail from '~/screens/ApprovalDetail';
import Runs from '~/screens/Runs';
import RunDetail from '~/screens/RunDetail';
import Principals from '~/screens/Principals';
import Workspaces from '~/screens/Workspaces';
import Nodes from '~/screens/Nodes';
import Audit from '~/screens/Audit';
import System from '~/screens/System';
import Knowledge from '~/screens/Knowledge';
import Automations from '~/screens/Automations';
import Login from '~/screens/Login';
import LoginCallback from '~/screens/LoginCallback';
import FactoryMetrics from '~/screens/FactoryMetrics';
import FactoryImprovements from '~/screens/FactoryImprovements';
import WorkspaceApps from '~/screens/WorkspaceApps';
import Factories from '~/screens/Factories';
import FactoryDetail from '~/screens/FactoryDetail';
import AgentChat from '~/screens/AgentChat';
import OrgChart from '~/screens/OrgChart';
import NotFound from '~/screens/NotFound';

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
      { path: 'approvals/:id', element: <ApprovalDetail /> },
      { path: 'runs', element: <Runs /> },
      { path: 'runs/:id', element: <RunDetail /> },
      { path: 'principals', element: <Principals /> },
      { path: 'workspaces', element: <Workspaces /> },
      { path: 'nodes', element: <Nodes /> },
      { path: 'audit', element: <Audit /> },
      { path: 'system', element: <System /> },
      { path: 'knowledge', element: <Knowledge /> },
      { path: 'automations', element: <Automations /> },
      { path: 'factories', element: <Factories /> },
      { path: 'factories/:id', element: <FactoryDetail /> },
      { path: 'factories/:id/metrics', element: <FactoryMetrics /> },
      { path: 'factories/:id/improvements', element: <FactoryImprovements /> },
      { path: 'chat', element: <AgentChat /> },
      { path: 'org', element: <OrgChart /> },
      { path: 'workspaces/:id/apps', element: <WorkspaceApps /> },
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
