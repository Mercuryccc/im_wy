// Vitest 根配置：收集全部包与应用的单测；组件测试用 jsdom。
// Vue 单文件组件经 @vitejs/plugin-vue 编译，与 Vite 构建同一条路径。
import { defineConfig } from 'vitest/config'
import vue from '@vitejs/plugin-vue'
import path from 'node:path'

export default defineConfig({
  plugins: [vue()],
  resolve: {
    alias: { '@': path.resolve(__dirname, 'apps/client/src') },
  },
  test: {
    environment: 'jsdom',
    setupFiles: [path.resolve(__dirname, 'vitest.setup.ts')],
    include: ['packages/*/src/**/*.test.ts', 'apps/*/src/**/*.test.ts'],
    // element-plus 要一起转换：由 Node 直接加载时，它用的 async-validator 取不到构造函数，表单校验会当成全部通过
    server: { deps: { inline: [/element-plus/] } },
  },
})
