import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { AppShell } from './components/AppShell';
import { ApiError } from './lib/api';
import { readPageData } from './lib/pageData';
import { Dashboard } from './pages/Dashboard';
import { AccountDetail } from './pages/AccountDetail';
import { Settings } from './pages/Settings';
import { Status } from './pages/Status';
import './index.css';

const page = readPageData();

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      // A rejected request is a real answer from the server, so only
      // transport failures are worth retrying.
      retry: (failureCount, error) =>
        error instanceof ApiError && error.status >= 400 && error.status < 500 ? false : failureCount < 2,
      refetchOnWindowFocus: true,
    },
    mutations: { retry: false },
  },
});

const TITLES: Record<string, string> = {
  dashboard: '总览', account: '账号详情', settings: '设置', status: '实时状态',
};

function App() {
  const title = TITLES[page.route] ?? '总览';
  return (
    <QueryClientProvider client={queryClient}>
      <AppShell page={page} title={title}>
          {page.route === 'status' ? (
            <Status />
          ) : page.route === 'settings' ? (
            <Settings />
          ) : page.route === 'account' ? (
            <AccountDetail id={page.accountId} currency={page.currency} />
          ) : (
            <Dashboard />
          )}
      </AppShell>
    </QueryClientProvider>
  );
}

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <App />
  </StrictMode>,
);
