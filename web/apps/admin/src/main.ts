// 管理后台入口（骨架）；按角色显示菜单的框架由「后台框架与公共组件」（admin-web-shell）交付。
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
