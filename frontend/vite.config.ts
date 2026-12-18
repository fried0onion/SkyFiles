import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

// SkyFiles frontend build.
// `base: './'` keeps asset URLs relative so the compiled bundle can be embedded
// in the Wails binary and served from wails.localhost or a custom scheme.
export default defineConfig({
  plugins: [react()],
  base: './',
  server: {
    host: '127.0.0.1',
    port: 9245,
    strictPort: true,
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    target: 'es2022',
    sourcemap: false,
    chunkSizeWarningLimit: 900,
  },
});
