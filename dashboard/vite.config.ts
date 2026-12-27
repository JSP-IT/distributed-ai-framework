/// <reference types="vitest/config" />
import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

export default defineConfig({
  plugins: [
    react(),
    // The script sets the theme, so the first paint waits for it: a dark page does not flash white.
    { name: 'theme-before-paint', transformIndexHtml: { order: 'post', handler: (html) => html.replace('<script type="module"', '<script type="module" blocking="render"') } },
  ],
  server: { port: 8522, strictPort: true, proxy: { '/api': 'http://127.0.0.1:8520' } },
  // The controller embeds dist/. The placeholder keeps the Go code compiling before the first build.
  build: { outDir: 'dist', emptyOutDir: true, sourcemap: false, assetsInlineLimit: 0 },
  test: { environment: 'jsdom', include: ['test/**/*.test.{ts,tsx}'] },
});
