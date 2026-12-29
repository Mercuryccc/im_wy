// 客户端单例：应用各处共用同一个连接层实例。
import { createClient, createRuntime, createSecretStore } from '@im/core'
import { version } from '../package.json'
import { invoke, isDesktop, serverUrl } from './desktop/bridge'
import { desktopStore } from './desktop/local-store'
import { installMockBackend } from './dev/mock-backend'

// 开发用假后端：只在 VITE_IM_MOCK=1 的开发构建里启用（见 dev/mock-backend.ts）。
// 生产构建里这个条件是常量 false，假后端连同它的示例数据不会被打包。
const mock = import.meta.env.DEV && import.meta.env.VITE_IM_MOCK === '1' ? installMockBackend() : undefined

export const MOCK_ENABLED = mock !== undefined

/** 桌面端的本地加密库（浏览器端为 undefined），远程擦除时连同其他本地数据一起删掉。 */
const localStore = desktopStore

/** 客户端版本（个人设置的“关于”显示，登录和建连时带给服务端）：只写在 package.json，桌面端的版本和它相同。 */
export const APP_VERSION = version

export const im = createClient({
  clientVersion: APP_VERSION,
  serverUrl: serverUrl(),
  fetcher: mock?.fetcher,
  socketFactory: mock?.socketFactory,
  // 桌面端：设备 ID 和刷新令牌经 DPAPI 加密后存本机；远程擦除时删掉本地库等全部本地数据
  runtime: isDesktop() ? { ...createRuntime(), store: createSecretStore(invoke) } : undefined,
  onWipe: localStore && (() => localStore.wipe()),
  deviceName: isDesktop() ? () => invoke<string>('device_name') : undefined,
})
