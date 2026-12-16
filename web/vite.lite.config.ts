import { renameSync, existsSync } from 'fs'
import { resolve } from 'path'
import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

const outDir = resolve(__dirname, '../internal/liteserver/dist')

export default defineConfig({
  plugins: [
    react(),
    {
      name: 'rename-lite-html',
      closeBundle() {
        const src = resolve(outDir, 'lite.html')
        const dst = resolve(outDir, 'index.html')
        if (existsSync(src)) {
          renameSync(src, dst)
        }
      },
    },
  ],
  build: {
    outDir: '../internal/liteserver/dist',
    emptyOutDir: true,
    sourcemap: false,
    rollupOptions: {
      input: resolve(__dirname, 'lite.html'),
    },
  },
  server: {
    port: 5174,
    proxy: {
      '/api': 'http://127.0.0.1:9301',
      '/healthz': 'http://127.0.0.1:9301',
    },
  },
})
