import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import tailwindcss from '@tailwindcss/vite';
import react from '@vitejs/plugin-react';
import { defineConfig, type Plugin } from 'vite';
import { csrfFromCookieHeader, readTemplate, renderAppHtml, routeFor } from './dev/renderAppHtml';

const BACKEND = 'http://127.0.0.1:18082';
const distDir = fileURLToPath(new URL('../internal/server/web/dist', import.meta.url));
const publicDir = fileURLToPath(new URL('./public', import.meta.url));
const templatePath = fileURLToPath(new URL('../internal/server/web/templates/app.html', import.meta.url));

/**
 * Stands in for the Go server while developing:
 *
 * - /login and /setup are proxied to the backend, and the stylesheet they
 *   link is served from the last build, so they are not unstyled.
 * - /, /accounts/{id} and /settings are rendered from app.html with the same
 *   data block the Go server embeds, then handed to Vite so the application
 *   is served from source with hot reload.
 */
function goServerStandIn(): Plugin {
  return {
    name: 'quotascan-go-server-stand-in',
    configureServer(server) {
      server.middlewares.use((req, res, next) => {
        const url = req.url ?? '/';
        const path = url.split('?')[0];
        const file =
          path === '/assets/app.css' ? 'app.css'
          : path === '/assets/theme.js' ? 'theme.js'
          : path === '/assets/favicon.svg' ? 'favicon.svg'
          : '';
        if (file) {
          const base = file === 'app.css' ? distDir : publicDir;
          try {
            const body = readFileSync(`${base}/${file}`);
            res.setHeader(
              'Content-Type',
              file.endsWith('.css') ? 'text/css; charset=utf-8'
              : file.endsWith('.js') ? 'text/javascript; charset=utf-8'
              : 'image/svg+xml',
            );
            res.setHeader('Cache-Control', 'no-store');
            res.end(body);
          } catch {
            res.statusCode = 404;
            res.end('run "npm run build" once so the server-rendered pages have a stylesheet');
          }
          return;
        }

        const target = req.method === 'GET' ? routeFor(path) : null;
        if (!target) {
          next();
          return;
        }

        // The real page data comes from the backend with the caller's
        // session. Without a session the defaults are fine: the application
        // reads everything else from the API itself.
        let currency: 'CNY' | 'USD' = 'CNY';
        let firingAlerts = 0;
        const siteTitle = 'QuotaScan';

        const send = async () => {
          let html: string;
          try {
            html = renderAppHtml({
              template: readTemplate(templatePath),
              title: target.route === 'settings' ? '设置' : target.route === 'account' ? '账号详情' : '总览',
              siteTitle,
              csrf: csrfFromCookieHeader(req.headers.cookie),
              devEntry: '/src/main.tsx',
              data: {
                route: target.route,
                accountId: target.accountId,
                currency,
                // The API does not expose the signed-in name, so the dev
                // stand-in uses the default administrator name.
                username: 'admin',
                siteTitle,
                version: 'dev',
                firingAlerts,
                path,
              },
            });
          } catch (error) {
            res.statusCode = 500;
            res.setHeader('Content-Type', 'text/plain; charset=utf-8');
            res.end(String(error));
            return;
          }
          const transformed = await server.transformIndexHtml(url, html);
          res.setHeader('Content-Type', 'text/html; charset=utf-8');
          res.setHeader('Cache-Control', 'no-store');
          res.end(transformed);
        };

        fetch(`${BACKEND}/api/summary`, {
          headers: { Accept: 'application/json', Cookie: req.headers.cookie ?? '' },
          signal: AbortSignal.timeout(2000),
        })
          .then(async (upstream) => {
            if (upstream.ok) {
              const body = (await upstream.json()) as { display_currency?: string; firing_alerts?: number };
              if (body.display_currency === 'USD') currency = 'USD';
              if (typeof body.firing_alerts === 'number') firingAlerts = body.firing_alerts;
            }
          })
          .catch(() => {
            // The backend is not running or the session is gone.
          })
          .then(send, send);
      });
    },
  };
}

export default defineConfig({
  plugins: [react(), tailwindcss(), goServerStandIn()],
  build: {
    outDir: '../internal/server/web/dist',
    emptyOutDir: true,
    cssCodeSplit: false,
    sourcemap: false,
    modulePreload: { polyfill: false },
    rollupOptions: {
      input: 'src/main.tsx',
      output: {
        entryFileNames: 'app.js',
        assetFileNames: 'app.[ext]',
        chunkFileNames: 'app-[name].js',
      },
    },
  },
  server: {
    port: 5173,
    proxy: {
      '/api': BACKEND,
      '/login': BACKEND,
      '/setup': BACKEND,
      '/logout': BACKEND,
      '/healthz': BACKEND,
    },
  },
});