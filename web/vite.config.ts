import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'

export default defineConfig({
  base: process.env.VITE_BASE_PATH || '/',
  plugins: [react(), tailwindcss()],
  build: {
    outDir: '../internal/api/dist',
    emptyOutDir: true,
  },
  server: {
    proxy: {
      // 127.0.0.1, not localhost: kan serve listens on IPv4 loopback only, and
      // Node may resolve localhost to ::1.
      '/api': { target: 'http://127.0.0.1:8080', ws: true },
    },
  },
})
