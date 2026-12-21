/**
 * 运行环境统一入口（Windows 客户端工程骨架交付项）。
 *
 * 浏览器端与桌面端共用同一套实现：检测到 Tauri 时 transport、store、
 * notifier 先沿用浏览器端的实现，桌面端特有替换在后续交付项接入——
 * store 换 SQLCipher 本地库（im-desktop-store）、notifier 换系统弹窗
 * （bg-desktop-tray）、transport 加桌面端直连（offline-desktop-p2p）。
 * 真正的 createClient({ transport, store, notifier }) 由 acct-core-login 交付。
 */

export type RuntimeKind = 'browser' | 'tauri'

/** Tauri 2 注入的全局对象；只在桌面端 WebView 里存在。 */
export function detectRuntime(): RuntimeKind {
  return typeof window !== 'undefined' && '__TAURI_INTERNALS__' in window
    ? 'tauri'
    : 'browser'
}

/** 连接传输：acct-core-login 交付 WebSocket 实现；两端共用。 */
export interface Transport {
  start(): Promise<void>
  stop(): Promise<void>
}

/** 本地存储适配：浏览器端只用内存（计划禁止浏览器端把消息写进本地存储）。 */
export interface Store {
  get(key: string): Promise<unknown>
  set(key: string, value: unknown): Promise<void>
}

/** 通知适配：浏览器端用 Notification；桌面端后续换系统弹窗与托盘闪烁。 */
export interface Notifier {
  notify(title: string, body: string): Promise<void>
}

export interface Runtime {
  kind: RuntimeKind
  transport: Transport
  store: Store
  notifier: Notifier
}

function browserTransport(): Transport {
  return {
    async start() {
      // acct-core-login 实现 WebSocket 连接
    },
    async stop() {},
  }
}

function memoryStore(): Store {
  const data = new Map<string, unknown>()
  return {
    async get(key) {
      return data.get(key)
    },
    async set(key, value) {
      data.set(key, value)
    },
  }
}

function webNotifier(): Notifier {
  return {
    async notify(title, body) {
      if (typeof Notification !== 'undefined' && Notification.permission === 'granted') {
        new Notification(title, { body })
      }
    },
  }
}

/** 前端启动时调用一次；Tauri 与浏览器拿到同一套实现。 */
export function createRuntime(): Runtime {
  return {
    kind: detectRuntime(),
    transport: browserTransport(),
    store: memoryStore(),
    notifier: webNotifier(),
  }
}
