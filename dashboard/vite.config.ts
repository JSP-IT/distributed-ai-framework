/// <reference types="vitest/config" />
import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

export default defineConfig({
  plugins: [react()],
  server: { port: 8522, strictPort: true, proxy: { '/api': 'http://127.0.0.1:8520' } },
  // The controller embeds dist/. The placeholder keeps the Go code compiling before the first build.
  build: { outDir: 'dist', emptyOutDir: true, sourcemap: false, assetsInlineLimit: 0 },
  test: { environment: 'jsdom', include: ['test/**/*.test.{ts,tsx}'] },
});
