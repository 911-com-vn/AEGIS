// F-learnings Task 8: library build (build:lib). Separate from vite.config.ts
// so the standalone app build (dist/) is untouched; output goes to dist-lib/.
import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import path from 'node:path';

export default defineConfig({
  plugins: [react()],
  resolve: { alias: { '~': path.resolve(__dirname, 'src') } },
  build: {
    outDir: 'dist-lib',
    emptyOutDir: true,
    sourcemap: true,
    lib: {
      entry: path.resolve(__dirname, 'src/lib-entries.ts'),
      formats: ['es'],
      fileName: () => 'aegis-console-lib.js',
    },
    rollupOptions: {
      external: ['react', 'react-dom', 'react/jsx-runtime'],
    },
  },
});
