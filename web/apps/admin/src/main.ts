// 管理后台入口：框架（admin-web-shell 交付）+ 业务页面（A 按写法文档添加）。
import { createApp } from 'vue'
import { createPinia } from 'pinia'
import ElementPlus from 'element-plus'
import zhCn from 'element-plus/es/locale/lang/zh-cn'
import 'element-plus/dist/index.css'
import 'element-plus/theme-chalk/dark/css-vars.css'
import '@im/ui/styles.css'
import './styles/admin.css'
import App from './App.vue'
import { createAdminRouter } from './router'
import { watchSession } from './session'
import { initTheme } from '@im/ui'

initTheme()

const app = createApp(App)
app.use(createPinia())
const router = createAdminRouter()
watchSession(router)
app.use(router)
app.use(ElementPlus, { locale: zhCn })
app.mount('#app')
