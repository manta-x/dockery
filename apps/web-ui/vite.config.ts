import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import tailwindcss from '@tailwindcss/vite';
import path from 'path';

// APP_VERSION is baked into the bundle at build time and rendered in
// the footer. The Dockerfile requires it as a build-arg; dev builds
// outside Docker (pnpm dev / pnpm build) default to "dev".
const APP_VERSION = process.env.APP_VERSION || 'dev';
const DOCKERY_DEV_URL = process.env.DOCKERY_DEV_URL || 'http://127.0.0.1:6000';

// https://vite.dev/config/
export default defineConfig({
  plugins: [react({}), tailwindcss()],
  resolve: {
    alias: {
      '@': path.resolve(__dirname, './src'),
    },
  },
  define: {
    __APP_VERSION__: JSON.stringify(APP_VERSION),
  },
  server: {
    proxy: {
      // The native binary and the development container both use :6000.
      '/api': { target: DOCKERY_DEV_URL, changeOrigin: true },
      // docker CLI token realm — same upstream
      '/token': { target: DOCKERY_DEV_URL, changeOrigin: true },
      // Raw registry API. The UI itself never calls /v2 (it goes through
      // /api/registry/*); kept for poking the registry from the browser.
      '/v2': { target: DOCKERY_DEV_URL, changeOrigin: true },
    },
  },
});
