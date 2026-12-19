import { useEffect, useState, type ReactNode } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { Activity, LayoutDashboard, LogOut, Monitor, Moon, Settings, Sun } from 'lucide-react';
import { csrfToken } from '../lib/api';
import { useLiveUpdates } from '../lib/events';
import { useAlerts } from '../lib/queries';
import { cycleTheme } from '../lib/theme';
import type { PageData } from '../types';
import { cx, IconButton, Toaster } from './ui';

function initial(name: string): string {
  for (const ch of name.trim()) return ch.toUpperCase();
  return '?';
}

const THEME_LABEL: Record<string, string> = {
  auto: '主题：跟随系统',
  light: '主题：浅色',
  dark: '主题：深色',
};

/**
 * The script in <head> owns the theme state, so the button reads the mode
 * back from it after every change. It also listens for the system colour
 * scheme, because "auto" resolves to a different theme when that changes.
 */
function ThemeToggle() {
  const [mode, setMode] = useState(() => window.__qsTheme?.mode() ?? 'auto');

  useEffect(() => {
    const mq = window.matchMedia('(prefers-color-scheme: dark)');
    const sync = () => setMode(window.__qsTheme?.mode() ?? 'auto');
    mq.addEventListener('change', sync);
    return () => mq.removeEventListener('change', sync);
  }, []);

  const label = THEME_LABEL[mode] ?? THEME_LABEL.auto;
  return (
    <IconButton
      label={`${label}，点击切换`}
      data-theme-toggle=""
      data-theme-mode={mode}
      onClick={() => {
        cycleTheme();
        setMode(window.__qsTheme?.mode() ?? 'auto');
      }}
    >
      {mode === 'light' ? (
        <Sun size={17} aria-hidden="true" />
      ) : mode === 'dark' ? (
        <Moon size={17} aria-hidden="true" />
      ) : (
        <Monitor size={17} aria-hidden="true" />
      )}
    </IconButton>
  );
}

/**
 * The frame every authenticated page shares: sidebar, top bar, mobile tab
 * bar, footer and the live event subscription.
 */
export function AppShell({ page, title, children }: { page: PageData; title: string; children: ReactNode }) {
  const qc = useQueryClient();
  useLiveUpdates(qc);
  const alerts = useAlerts();
  const firing = alerts.data?.length ?? page.firingAlerts;
  const onDashboard = page.path === '/' || page.path.startsWith('/accounts/');
  const onSettings = page.path === '/settings';
  const onStatus = page.path === '/status';

  return (
    <div className="app">
      <aside className="sidebar">
        <a className="brand" href="/">
          <span className="brand-mark" aria-hidden="true">
            <svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round">
              <path d="M21 12a9 9 0 1 1-3-6.7" />
              <path d="M21 4v5h-5" />
            </svg>
          </span>
          <span>{page.siteTitle}</span>
        </a>
        <nav className="nav" aria-label="主导航">
          <a className={cx('nav-link', onDashboard && 'is-active')} href="/" aria-current={onDashboard ? 'page' : undefined}>
            <LayoutDashboard size={18} aria-hidden="true" />
            <span>总览</span>
          </a>
          <a className={cx('nav-link', onSettings && 'is-active')} href="/settings" aria-current={onSettings ? 'page' : undefined}>
            <Settings size={18} aria-hidden="true" />
            <span>设置</span>
          </a>
          <a className={cx('nav-link', onStatus && 'is-active')} href="/status"
            aria-current={onStatus ? 'page' : undefined}>
            <Activity size={18} aria-hidden="true" />
            <span>实时状态</span>
          </a>
        </nav>
        <div className="sidebar-foot">每 20 秒检查一次到期账号</div>
      </aside>

      <div className="main">
        <header className="topbar">
          <div className="topbar-left">
            <h1 className="page-title">{title}</h1>
            {firing > 0 ? (
              <a className="pill pill-danger pill-link" href="/#alerts">
                {firing} 条告警
              </a>
            ) : null}
          </div>
          <div className="topbar-right">
            <ThemeToggle />
            <div className="user">
              <span className="user-avatar" aria-hidden="true">
                {initial(page.username)}
              </span>
              <span className="user-name">{page.username}</span>
            </div>
            <form method="post" action="/logout" className="inline-form">
              <input type="hidden" name="csrf_token" value={csrfToken()} />
              <button type="submit" className="btn btn-ghost btn-sm">
                <LogOut size={15} aria-hidden="true" />
                退出
              </button>
            </form>
          </div>
        </header>

        <main className="content">{children}</main>

        <footer className="foot">QuotaScan v{page.version} · 数据保存在本机 SQLite</footer>
      </div>

      <nav className="tabbar" aria-label="主导航（移动端）">
        <a className={cx('tabbar-link', onDashboard && 'is-active')} href="/" aria-current={onDashboard ? 'page' : undefined}>
          <LayoutDashboard size={20} aria-hidden="true" />
          <span>总览</span>
        </a>
        <a className={cx('tabbar-link', onSettings && 'is-active')} href="/settings" aria-current={onSettings ? 'page' : undefined}>
          <Settings size={20} aria-hidden="true" />
          <span>设置</span>
        </a>
        <a className={cx('tabbar-link', onStatus && 'is-active')} href="/status" aria-current={onStatus ? 'page' : undefined}>
          <Activity size={20} aria-hidden="true" />
          <span>状态</span>
        </a>
      </nav>

      <Toaster />
    </div>
  );
}
