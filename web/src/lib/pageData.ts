import type { Currency, PageData, Route } from '../types';

const fallback: PageData = {
  route: 'dashboard',
  accountId: null,
  currency: 'CNY',
  username: '',
  siteTitle: 'QuotaScan',
  version: '',
  firingAlerts: 0,
  path: '/',
};

const routes: Route[] = ['dashboard', 'account', 'settings', 'status'];

/** Reads the JSON block the server embedded. A broken block never throws. */
export function readPageData(): PageData {
  const el = document.getElementById('page-data');
  const text = el?.textContent;
  if (!text) return fallback;
  let raw: Record<string, unknown>;
  try {
    raw = JSON.parse(text) as Record<string, unknown>;
  } catch {
    return fallback;
  }
  const route = routes.includes(raw.route as Route) ? (raw.route as Route) : fallback.route;
  const currency: Currency = raw.currency === 'USD' ? 'USD' : 'CNY';
  return {
    route,
    accountId: typeof raw.accountId === 'number' ? raw.accountId : null,
    currency,
    username: typeof raw.username === 'string' ? raw.username : '',
    siteTitle: typeof raw.siteTitle === 'string' && raw.siteTitle ? raw.siteTitle : 'QuotaScan',
    version: typeof raw.version === 'string' ? raw.version : '',
    firingAlerts: typeof raw.firingAlerts === 'number' ? raw.firingAlerts : 0,
    path: typeof raw.path === 'string' ? raw.path : fallback.path,
  };
}
