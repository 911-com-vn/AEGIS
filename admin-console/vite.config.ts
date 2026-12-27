import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';
import path from 'node:path';
import fs from 'node:fs';

// Keep .gitkeep in outDir after emptyOutDir wipes stale assets so Go's
// `//go:embed all:dist` always finds a non-empty directory on fresh checkouts.
function keepGitkeep() {
  let outDir = 'dist';
  return {
    name: 'keep-gitkeep',
    configResolved(cfg: { build: { outDir: string } }) {
      outDir = cfg.build.outDir;
    },
    closeBundle() {
      fs.mkdirSync(outDir, { recursive: true });
      fs.writeFileSync(path.join(outDir, '.gitkeep'), '');
    },
  };
}

export default defineConfig({
  plugins: [react(), keepGitkeep()],
  base: '/admin/',
  server: { port: 5173 },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    sourcemap: true,
    chunkSizeWarningLimit: 600,
  },
  resolve: {
    alias: { '~': path.resolve(__dirname, 'src') },
  },
});
