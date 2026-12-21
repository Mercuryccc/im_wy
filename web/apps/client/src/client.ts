// 客户端单例：应用各处共用同一个连接层实例。
import { createClient } from '@im/core'

export const im = createClient({ clientVersion: '0.1.0' })
