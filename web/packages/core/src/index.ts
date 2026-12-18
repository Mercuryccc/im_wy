/**
 * @im/core：连接层与登录（acct-core-login 交付项）。
 *
 * IM 核心逻辑只写在这里、不依赖 Vue：连接层与登录在本交付项交付，
 * 同步引擎与消息状态（im-core-sync）、桌面端存储/传输适配与降级状态机
 * （im-desktop-store / offline-desktop-p2p）在后续交付项扩展。
 * 对外接口形状以技术设计「@im/core 对外接口」为准（文档未入库，届时对齐）。
 */

export {
  detectRuntime,
  createRuntime,
  type Transport,
  type Store,
  type Notifier,
  type Runtime,
  type RuntimeKind,
} from './runtime'
export { AuthApi, ApiError, type FetchLike } from './api'
export { WsTransport, type WsStatus, type KickedInfo, type WsTransportOptions } from './ws'
export { createClient, type ImClient, type ImState, type CreateClientOptions } from './client'
export { HlcClock, parseHlc, encodeHlc, compareHlc, compareMessageOrder, type HlcValue } from './hlc'
export { uuid7, isUuid7 } from './uuid7'
export {
  createMemorySyncStore,
  type SyncStore,
  type StoredConversation,
  type StoredMessage,
  type StoredContact,
  type MemberRead,
} from './store-adapter'
export {
  SyncEngine,
  type SyncEngineOptions,
  type SyncStore as SyncStorePort,
  type MessageSendStatus,
  type SendStateChange,
  type RemindEvent,
} from './sync'
