/**
 * 桌面端与 Rust 的桥（「截图、标注与桌面端文件集成」）。
 *
 * 直接用 Tauri 2 注入页面的 window.__TAURI_INTERNALS__，不引入 @tauri-apps/api（不改 npm 依赖）：
 * - invoke：调用 desktop/src-tauri 里注册的命令；参数名按 Tauri 的约定写成驼峰（Rust 里是下划线）。
 *   参数是 Uint8Array 时作为原始字节发送（Rust 用 tauri::ipc::Request 读），不经过 JSON。
 * - listen：订阅 Rust 发出的事件（plugin:event|listen，与 @tauri-apps/api 的 listen 相同）；
 *   emitTo：发事件给别的窗口（plugin:event|emit_to），托盘菜单、右下角提醒窗口和主窗口之间用它对话。
 * - Channel：命令执行中往前端推进度（Rust 的 tauri::ipc::Channel）；每条消息是 { message, index }，结束时 { end: true }。
 * 浏览器里没有 __TAURI_INTERNALS__，isDesktop() 为 false，其余函数不会被调用。
 */

interface TauriInternals {
  invoke(cmd: string, args?: unknown, options?: unknown): Promise<unknown>
  transformCallback(cb: (data: unknown) => void, once?: boolean): number
  unregisterCallback?(id: number): void
  metadata?: { currentWindow?: { label?: string } }
}

interface EventInternals {
  unregisterListener?(event: string, id: number): void
}

type TauriWindow = { __TAURI_INTERNALS__?: TauriInternals; __TAURI_EVENT_PLUGIN_INTERNALS__?: EventInternals }

function tauri(): TauriInternals {
  const t = typeof window === 'undefined' ? undefined : (window as unknown as TauriWindow).__TAURI_INTERNALS__
  if (!t) throw new Error('不在桌面端')
  return t
}

/** 是否运行在桌面端（Tauri 的 WebView 里）。 */
export function isDesktop(): boolean {
  return typeof window !== 'undefined' && '__TAURI_INTERNALS__' in window
}

/** 安装包配置的服务器地址（desktop/src-tauri/src/plugins/server.rs 注入）；浏览器端和开发时没有。 */
export function serverUrl(): string | undefined {
  return isDesktop() ? (window as { __IM_SERVER__?: string }).__IM_SERVER__ : undefined
}

/** Rust 命令返回的错误是字符串；包成 Error，界面按 message 显示。 */
export class DesktopError extends Error {}

/** 当前窗口的标签（主窗口是 main，截图遮罩窗口是 capture-0、capture-1…）。 */
export function windowLabel(): string {
  return tauri().metadata?.currentWindow?.label ?? ''
}

export async function invoke<T>(cmd: string, args?: Record<string, unknown> | Uint8Array): Promise<T> {
  try {
    return (await tauri().invoke(cmd, args ?? {})) as T
  } catch (e) {
    throw e instanceof Error ? e : new DesktopError(typeof e === 'string' ? e : '桌面端操作失败')
  }
}

/** 订阅事件，返回取消订阅的函数。payload 原样交给 handler。 */
export async function listen<T>(event: string, handler: (payload: T) => void): Promise<() => void> {
  const t = tauri()
  const cb = t.transformCallback((e) => handler((e as { payload: T }).payload))
  const id = (await t.invoke('plugin:event|listen', { event, target: { kind: 'Any' }, handler: cb })) as number
  return () => {
    ;(window as unknown as TauriWindow).__TAURI_EVENT_PLUGIN_INTERNALS__?.unregisterListener?.(event, id)
    void t.invoke('plugin:event|unlisten', { event, eventId: id }).catch(() => undefined)
    t.unregisterCallback?.(cb)
  }
}

/** 发事件给某个窗口（标签如 main、notify），对方用 listen 收。 */
export async function emitTo(label: string, event: string, payload?: unknown): Promise<void> {
  await tauri().invoke('plugin:event|emit_to', { target: { kind: 'WebviewWindow', label }, event, payload })
}

/** 命令执行中往前端推消息的通道：作为命令参数传给 Rust（序列化成 __CHANNEL__:id）。 */
export class Channel<T> {
  readonly id: number
  private closed = false

  constructor(onMessage: (message: T) => void) {
    const t = tauri()
    this.id = t.transformCallback((raw) => {
      const data = raw as { message?: T; end?: boolean }
      if (data.end) this.close()
      else if (!this.closed) onMessage(data.message as T)
    })
  }

  close(): void {
    if (this.closed) return
    this.closed = true
    tauri().unregisterCallback?.(this.id)
  }

  /** Tauri 序列化命令参数时认这个方法（scripts/process-ipc-message-fn.js），toJSON 是同样的结果。 */
  __TAURI_TO_IPC_KEY__(): string {
    return `__CHANNEL__:${this.id}`
  }

  toJSON(): string {
    return this.__TAURI_TO_IPC_KEY__()
  }
}
