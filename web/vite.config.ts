import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

export default defineConfig({
  plugins: [react()],
  build: {
    outDir: '../internal/server/dist',
    emptyOutDir: true,
    sourcemap: false,
  },
  server: {
    port: 5173,
    proxy: {
      '/api': 'http://127.0.0.1:9300',
      '/proxy': 'http://127.0.0.1:9300',
      '/healthz': 'http://127.0.0.1:9300',
    },
  },
})
