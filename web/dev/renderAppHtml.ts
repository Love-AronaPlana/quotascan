import { readFileSync } from 'node:fs';

/**
 * Renders internal/server/web/templates/app.html the way the Go server
 * does, for the Vite dev server.
 *
 * It is a stand-in, not a template engine: it replaces the placeholders the
 * template uses and fails loudly when the template gains a new one, so the
 * two never drift apart silently.
 */

export type DevRoute = 'dashboard' | 'account' | 'settings';

export interface DevPageData {
  route: DevRoute;
  accountId: number | null;
  currency: 'CNY' | 'USD';
  username: string;
  siteTitle: string;
  version: string;
  firingAlerts: number;
  path: string;
}

export interface RenderOptions {
  /** Contents of app.html, including its {{define}} wrapper. */
  template: string;
  title: string;
  siteTitle: string;
  csrf: string;
  data: DevPageData;
  /**
   * Dev only. When set, the bundle entry is rewritten to this URL and the
   * stylesheet link is dropped, so Vite serves the sources with hot reload.
   */
  devEntry?: string;
}

const WRAPPER = /^\s*\{\{define "content"\}\}([\s\S]*)\{\{end\}\}\s*$/;

function escapeText(value: string): string {
  return value.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
}

function escapeAttr(value: string): string {
  return escapeText(value).replace(/"/g, '&quot;');
}

/** The same escaping encoding/json applies inside an HTML script block. */
function jsonForScript(value: unknown): string {
  return JSON.stringify(value)
    .replace(/</g, '\\u003c')
    .replace(/>/g, '\\u003e')
    .replace(/&/g, '\\u0026')
    .replace(/\u2028/g, '\\u2028')
    .replace(/\u2029/g, '\\u2029');
}

export function readTemplate(path: string): string {
  return readFileSync(path, 'utf8');
}

export function renderAppHtml(options: RenderOptions): string {
  const match = WRAPPER.exec(options.template);
  if (!match) {
    throw new Error('app.html does not have the expected {{define "content"}} wrapper');
  }
  let html = match[1];
  html = html.replace(/\{\{\.CSRFToken\}\}/g, () => escapeAttr(options.csrf));
  html = html.replace(/\{\{\.Title\}\}/g, () => escapeText(options.title));
  html = html.replace(/\{\{\.SiteTitle\}\}/g, () => escapeText(options.siteTitle));
  html = html.replace(/\{\{jsonAttr \.PageData\}\}/g, () => jsonForScript(options.data));

  if (options.devEntry) {
    const entry = '<script type="module" src="/assets/app.js"></script>';
    const stylesheet = '<link rel="stylesheet" href="/assets/app.css">';
    if (!html.includes(entry) || !html.includes(stylesheet)) {
      throw new Error('app.html no longer references /assets/app.js and /assets/app.css');
    }
    html = html.replace(entry, `<script type="module" src="${options.devEntry}"></script>`);
    html = html.replace(stylesheet, '');
  }

  if (html.includes('{{')) {
    throw new Error('app.html still has template placeholders the dev renderer does not know');
  }
  return html;
}

export function routeFor(path: string): { route: DevRoute; accountId: number | null } | null {
  if (path === '/') return { route: 'dashboard', accountId: null };
  if (path === '/settings') return { route: 'settings', accountId: null };
  const detail = /^\/accounts\/(\d+)\/?$/.exec(path);
  if (detail) return { route: 'account', accountId: Number(detail[1]) };
  return null;
}

/** Reads the CSRF cookie the Go server issued, under either cookie name. */
export function csrfFromCookieHeader(header: string | undefined): string {
  if (!header) return '';
  for (const name of ['__Host-qs_csrf', 'qs_csrf']) {
    for (const part of header.split(';')) {
      const [key, ...rest] = part.trim().split('=');
      if (key === name) return decodeURIComponent(rest.join('='));
    }
  }
  return '';
}
