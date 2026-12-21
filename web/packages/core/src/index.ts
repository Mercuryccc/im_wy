/**
 * @im/core 空壳（前端工程骨架交付项）。
 *
 * IM 核心逻辑只写在这里、不依赖 Vue：连接层与登录（acct-core-login）、
 * 同步引擎与消息状态（im-core-sync）、桌面端存储/传输适配与降级状态机
 * （im-desktop-store / offline-desktop-p2p）。
 * 对外接口形状以技术设计「@im/core 对外接口」为准（文档未入库，届时对齐）。
 */

/** 客户端运行模式：浏览器端与桌面端共用同一套传输实现。 */
export type RuntimeKind = 'browser' | 'tauri'

/** 连接状态机状态（ws.md：重连/降级/补传的顶层状态，acct-core-login / im-core-sync 细化）。 */
export type ConnectionState = 'online' | 'reconnecting' | 'degraded' | 'resyncing'

export interface ClientOptions {
  runtime: RuntimeKind
}

/** 占位导出：acct-core-login 起替换为 createClient({ transport, store, notifier })。 */
export function describeRuntime(options: ClientOptions): string {
  return `im-core runtime=${options.runtime}`
}
export {
  detectRuntime,
  createRuntime,
  type Transport,
  type Store,
  type Notifier,
  type Runtime,
} from './runtime'
