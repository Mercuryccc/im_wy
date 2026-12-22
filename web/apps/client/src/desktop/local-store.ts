/**
 * 桌面端的本地加密库（「本地加密库、登录态与本地搜索」）：同步引擎的存储和本地搜索，退出登录后还在。
 * 浏览器端没有，消息只在内存里。
 *
 * 单独成一个模块，不放在 client.ts：组件测试用 vi.mock 替换 client 时不用跟着补这个导出。
 */
import { createDesktopSyncStore } from '@im/core'
import { invoke, isDesktop } from './bridge'

export const desktopStore = isDesktop()
  ? createDesktopSyncStore(invoke, (e) => console.error('本地加密库打不开，这次登录的聊天记录不保存到本机', e))
  : undefined
