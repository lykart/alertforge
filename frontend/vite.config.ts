import { fileURLToPath } from 'node:url'
import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

const prefix = (process.env.ALERTFORGE_ROUTE_PREFIX || '').replace(/\/+$/, '')
const proxy = process.env.ALERTFORGE_PROXY || 'http://127.0.0.1:9093'

export default defineConfig(({ command }) => ({
  base: command === 'build' ? './' : `${prefix}/ui/`,
  plugins: [react(), tailwindcss()],
  resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
  server: {
    proxy: {
      [`${prefix}/api`]: proxy,
      [`${prefix}/auth`]: proxy,
    },
  },
}))
