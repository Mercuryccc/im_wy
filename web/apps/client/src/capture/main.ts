// 截图遮罩页的入口（capture.html，「截图、标注与桌面端文件集成」）：桌面端每块显示器一个遮罩窗口加载它。
// 只有截图界面，不加载聊天界面和 Element Plus；外观跟随客户端（同源的 localStorage 里的外观设置）。
import { createApp } from 'vue'
import { initTheme } from '@im/ui'
import '@im/ui/styles.css'
import '../styles/base.css'
import CaptureApp from './CaptureApp.vue'

initTheme()
createApp(CaptureApp).mount('#app')
