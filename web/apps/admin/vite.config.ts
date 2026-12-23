import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

export default defineConfig({
  // 与聊天页同一个站点，挂在 /admin/ 下（聊天页导航栏的入口也指向这里）
  base: '/admin/',
  plugins: [vue()],
  server: {
    // 5173 被 client 占用（桌面端壳指向它），后台用 5174
    port: 5174,
    strictPort: true,
    // 接口桩联调：/api 代理到 make stub（127.0.0.1:8080），与 client 的写法一致，页面和接口同源才能保存登录 Cookie
    proxy: {
      '/api': { target: 'http://127.0.0.1:8080', changeOrigin: true },
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
  },
})
