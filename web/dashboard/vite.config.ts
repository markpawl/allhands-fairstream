import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

export default defineConfig({
  base: '/dashboard/',
  plugins: [react()],
  server: {
    port: 5174,
    proxy: { '/admin': 'http://127.0.0.1:12001' },
  },
  build: { outDir: 'dist', emptyOutDir: true },
});
