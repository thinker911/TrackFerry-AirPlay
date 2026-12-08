import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

declare const process: { env: Record<string, string | undefined> };

const root = fileURLToPath(new URL('.', import.meta.url));

// The one place the version lives is ../VERSION. The page is told which version it was
// built as, and the service worker's cache is named after it, so a new build never serves
// the old page out of a cache left behind by the previous one.
const version = readFileSync(root + '../VERSION', 'utf8').trim();

function versionedServiceWorker() {
  return {
    name: 'trackferry-version',
    closeBundle() {
      const file = root + '../internal/webui/dist/sw.js';
      if (!existsSync(file)) return;
      const src = readFileSync(file, 'utf8');
      const stamped = src.replaceAll('__VERSION__', version);
      if (stamped !== src) writeFileSync(file, stamped);
    },
  };
}

// The production build is embedded into the Go binary (internal/webui). In development,
// API calls are proxied to a local `trackferry serve` (TRACKFERRY_API, default :18561).
export default defineConfig({
  plugins: [react(), versionedServiceWorker()],
  define: { __APP_VERSION__: JSON.stringify(version) },
  build: { outDir: '../internal/webui/dist', emptyOutDir: true, assetsInlineLimit: 0 },
  server: {
    proxy: {
      '/api': process.env.TRACKFERRY_API ?? 'http://127.0.0.1:18561',
      '/healthz': process.env.TRACKFERRY_API ?? 'http://127.0.0.1:18561',
    },
  },
});
