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
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
  },
})
