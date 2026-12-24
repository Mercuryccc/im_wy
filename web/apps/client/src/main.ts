// 浏览器端与桌面端共用的聊天界面入口。
// 主界面（im-web-main）的样式：设计令牌在 @im/ui，基础组件样式在 styles/base.css，窗口框架在 styles/frame.css。
import { createApp } from 'vue'
import { createPinia } from 'pinia'
import ElementPlus from 'element-plus'
import 'element-plus/dist/index.css'
import 'element-plus/theme-chalk/dark/css-vars.css'
import '@im/ui/styles.css'
import './styles/base.css'
import './styles/frame.css'
import App from './App.vue'
import { initTheme } from '@im/ui'
import { isDesktop } from './desktop/bridge'
import { initDesktop } from './desktop'

initTheme()

// 文件拖到聊天区以外的地方松开时，浏览器默认会打开这个文件、离开当前页面：拦下来（聊天区自己处理拖放）
for (const type of ['dragover', 'drop'] as const) {
  window.addEventListener(type, (e) => {
    if (e.dataTransfer && Array.from(e.dataTransfer.types).includes('Files')) e.preventDefault()
  })
}

const mount = () => void createApp(App).use(createPinia()).use(ElementPlus).mount('#app')
if (isDesktop()) void initDesktop().finally(mount)
else mount()
