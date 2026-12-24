import { fileURLToPath, URL } from 'node:url'
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

// 开发环境配置 @ 路径别名与后端代理，避免改动后端 CORS 配置。
// Configure @ path alias and proxy API/health/metrics requests to the Go server during dev.
export default defineConfig({
  plugins: [vue()],
  resolve: {
    alias: {
      '@': fileURLToPath(new URL('./src', import.meta.url)),
    },
  },
  server: {
    port: 5173,
    proxy: {
      '/api': 'http://127.0.0.1:18080',
      '/healthz': 'http://127.0.0.1:18080',
      '/metrics': 'http://127.0.0.1:18080',
    },
  },
})
