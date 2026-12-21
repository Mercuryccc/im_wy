// 客户端单例：应用各处共用同一个连接层实例。
import { createClient, createDesktopSyncStore, createRuntime, createSecretStore } from '@im/core'
import { invoke, isDesktop } from './desktop/bridge'
import { installMockBackend } from './dev/mock-backend'

// 开发用假后端：只在 VITE_IM_MOCK=1 的开发构建里启用（见 dev/mock-backend.ts）。
// 生产构建里这个条件是常量 false，假后端连同它的示例数据不会被打包。
const mock = import.meta.env.DEV && import.meta.env.VITE_IM_MOCK === '1' ? installMockBackend() : undefined

export const MOCK_ENABLED = mock !== undefined

/** 客户端版本（个人设置的“关于”显示，登录和建连时带给服务端）。 */
export const APP_VERSION = '0.1.0'

/**
 * 桌面端的本地加密库：同步引擎的存储和本地搜索，退出登录后还在（「本地加密库、登录态与本地搜索」）。
 * 浏览器端没有，消息只在内存里。
 */
export const desktopStore = isDesktop()
  ? createDesktopSyncStore(invoke, (e) => console.error('本地加密库打不开，这次登录的聊天记录不保存到本机', e))
  : undefined

export const im = createClient({
  clientVersion: APP_VERSION,
  fetcher: mock?.fetcher,
  socketFactory: mock?.socketFactory,
  // 桌面端：设备 ID 和刷新令牌经 DPAPI 加密后存本机；远程擦除时删掉本地库等全部本地数据
  runtime: isDesktop() ? { ...createRuntime(), store: createSecretStore(invoke) } : undefined,
  onWipe: desktopStore && (() => desktopStore.wipe()),
})
