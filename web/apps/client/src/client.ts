// 客户端单例：应用各处共用同一个连接层实例。
import { createClient } from '@im/core'
import { installMockBackend } from './dev/mock-backend'

// 开发用假后端：只在 VITE_IM_MOCK=1 的开发构建里启用（见 dev/mock-backend.ts）。
// 生产构建里这个条件是常量 false，假后端连同它的示例数据不会被打包。
const mock = import.meta.env.DEV && import.meta.env.VITE_IM_MOCK === '1' ? installMockBackend() : undefined

export const MOCK_ENABLED = mock !== undefined

/** 客户端版本（个人设置的“关于”显示，登录和建连时带给服务端）。 */
export const APP_VERSION = '0.1.0'

export const im = createClient({
  clientVersion: APP_VERSION,
  fetcher: mock?.fetcher,
  socketFactory: mock?.socketFactory,
})
