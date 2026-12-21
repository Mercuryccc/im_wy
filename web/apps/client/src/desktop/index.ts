/**
 * 桌面端入口：只在 Tauri 的 WebView 里由 main.ts 调用一次，把桌面端能力接到共用界面的接入点上
 * （im/transfers.ts 的 desktopHooks）。浏览器端不加载这里的任何功能。
 */
import { desktopHooks } from '../im/transfers'
import { installCapture } from './capture'
import { installDownloads } from './download'
import { forgetAccount, installFileHooks, restoreUploads } from './files'
import { installKeepalive } from './keepalive'
import { installNotify } from './notify'
import { installTray } from './tray'

export function initDesktop(): void {
  installFileHooks()
  installKeepalive()
  installTray()
  installNotify()
  desktopHooks.loggedIn = (userId) => void restoreUploads(userId)
  desktopHooks.loggedOut = forgetAccount
  void installDownloads().catch(() => undefined)
  void installCapture().catch(() => undefined)
}
