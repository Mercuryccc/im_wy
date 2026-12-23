import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import path from 'node:path'
import { noRemoteUrls } from './vite/no-remote'
import { pdfjsAssets } from './vite/pdfjs'

export default defineConfig({
  plugins: [vue(), pdfjsAssets(), noRemoteUrls()],
  // PDF.js 的 worker 是 ES 模块
  worker: { format: 'es' },
  resolve: {
    alias: { '@': path.resolve(__dirname, 'src') },
  },
  server: {
    // 桌面端壳（eng-desktop-skeleton）的 devUrl 固定指向 5173，端口必须钉死
    port: 5173,
    strictPort: true,
    // 接口桩联调：/api、/readyz、/ws 代理到 make stub（127.0.0.1:8080），页面与接口同源
    // （docs/api/stub.md：Cookie im_rt 带 Secure，浏览器只在同源 https/localhost 下保存）
    proxy: {
      '/api': { target: 'http://127.0.0.1:8080', changeOrigin: true },
      '/readyz': { target: 'http://127.0.0.1:8080', changeOrigin: true },
      '/ws': { target: 'ws://127.0.0.1:8080', ws: true },
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    rollupOptions: {
      // capture.html：桌面端的截图遮罩页（「截图、标注与桌面端文件集成」）
      // popup.html：桌面端的托盘菜单和右下角提醒（「托盘常驻、通知与开机自启」）
      input: {
        main: path.resolve(__dirname, 'index.html'),
        capture: path.resolve(__dirname, 'capture.html'),
        popup: path.resolve(__dirname, 'popup.html'),
      },
    },
  },
})
