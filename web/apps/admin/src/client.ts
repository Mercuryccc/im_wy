// 管理后台的连接层实例：只调 REST（ws.md：管理后台不建 WebSocket）。
// 与聊天页共用同一浏览器会话（auth.md：同一浏览器的 im_rt 算同一个终端）。
import { createClient } from '@im/core'
import { version } from '../package.json'
import { adminFetch } from './api/fetch'

export const adminClient = createClient({ realtime: false, clientVersion: version, fetcher: adminFetch })
