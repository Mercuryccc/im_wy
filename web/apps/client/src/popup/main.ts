// 桌面端小窗口的入口（popup.html，「托盘常驻、通知与开机自启」）：托盘菜单（traymenu）和右下角提醒（notify）
// 两个无边框透明窗口加载它，按窗口标签挂不同的界面。不加载聊天界面和 Element Plus；
// 外观跟随客户端（同源的 localStorage 里的外观设置），主窗口里改了外观，小窗口跟着变。
import { createApp } from 'vue'
import { initTheme, setThemeMode } from '@im/ui'
import '@im/ui/styles.css'
import '../styles/base.css'
import './popup.css'
import { windowLabel } from '../desktop/bridge'
import NotifyApp from './NotifyApp.vue'
import TrayMenu from './TrayMenu.vue'

initTheme()
window.addEventListener('storage', (e) => {
  if (e.key === 'im.theme' && (e.newValue === 'light' || e.newValue === 'dark' || e.newValue === 'system')) setThemeMode(e.newValue)
})

const label = windowLabel()
if (label === 'traymenu') createApp(TrayMenu).mount('#app')
else if (label === 'notify') createApp(NotifyApp).mount('#app')
