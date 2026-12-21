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

initTheme()

createApp(App).use(createPinia()).use(ElementPlus).mount('#app')
