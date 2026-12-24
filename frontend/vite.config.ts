import { fileURLToPath } from 'node:url'
import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

export default defineConfig({
  base: '/ui/',
  plugins: [react(), tailwindcss()],
  resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
  server: {
    proxy: {
      '/api': process.env.ALERTFORGE_PROXY || 'http://127.0.0.1:9093',
      '/auth': process.env.ALERTFORGE_PROXY || 'http://127.0.0.1:9093',
    },
  },
})
