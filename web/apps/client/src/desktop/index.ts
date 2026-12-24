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
import { installP2P } from './p2p'
import { installTray } from './tray'

/** 等直连端口开始监听最多这么久：认证时要把本机地址报给服务器，晚了这次在线期间别人就连不到。 */
const BIND_WAIT_MS = 1500

export async function initDesktop(): Promise<void> {
  installFileHooks()
  installKeepalive()
  installTray()
  installNotify()
  desktopHooks.loggedIn = (userId) => void restoreUploads(userId)
  desktopHooks.loggedOut = forgetAccount
  void installDownloads().catch(() => undefined)
  void installCapture().catch(() => undefined)
  await Promise.race([installP2P().catch(() => undefined), new Promise((r) => setTimeout(r, BIND_WAIT_MS))])
}
