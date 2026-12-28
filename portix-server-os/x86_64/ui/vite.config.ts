import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

export default defineConfig({
  plugins: [react()],
  build: {
    target: 'safari15',
    outDir: '../serverd/internal/api/webdist',
    emptyOutDir: true,
    sourcemap: false,
  },
  server: {
    proxy: {
      '/api': 'http://127.0.0.1:8443',
      '/ws': { target: 'ws://127.0.0.1:8443', ws: true },
    },
  },
});
