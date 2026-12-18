// 聊天界面入口（骨架）：主界面由 acct-core-login、im-web-main 逐步实现。
import { createApp } from 'vue'
import { createPinia } from 'pinia'
import ElementPlus from 'element-plus'
import 'element-plus/dist/index.css'
import 'element-plus/theme-chalk/dark/css-vars.css'
import '@im/ui/styles.css'
import App from './App.vue'
import { initTheme } from '@im/ui'

initTheme()

createApp(App).use(createPinia()).use(ElementPlus).mount('#app')
