// 测试用的假 Tauri：代替 window.__TAURI_INTERNALS__，命令结果由测试给出（handlers），调用记在 calls 里。
export type Args = Record<string, unknown>

export function fakeTauri() {
  const handlers: Record<string, (args: Args) => unknown> = {}
  const calls: Array<[string, Args]> = []
  const callbacks = new Map<number, (data: unknown) => void>()
  /** 事件名 → 订阅时给的回调号（默认的 plugin:event|listen 记下来，emit 用）。 */
  const listeners = new Map<string, number[]>()
  let next = 1

  const internals = {
    // 与 Tauri 一样把参数按 JSON 序列化（Channel 变成 __CHANNEL__:id）
    invoke: async (cmd: string, args: Args = {}) => {
      const sent = JSON.parse(JSON.stringify(args)) as Args
      calls.push([cmd, sent])
      const h = handlers[cmd]
      if (!h) throw `没有命令 ${cmd}`
      return h(sent)
    },
    transformCallback: (cb: (data: unknown) => void) => {
      const id = next++
      callbacks.set(id, cb)
      return id
    },
    unregisterCallback: (id: number) => void callbacks.delete(id),
  }

  function reset(): void {
    for (const k of Object.keys(handlers)) delete handlers[k]
    calls.length = 0
    callbacks.clear()
    listeners.clear()
    handlers['plugin:event|listen'] = ({ event, handler }) => {
      listeners.set(String(event), [...(listeners.get(String(event)) ?? []), Number(handler)])
      return Number(handler)
    }
    handlers['plugin:event|unlisten'] = () => undefined
  }
  reset()

  return {
    handlers,
    calls,
    callbacks,
    internals,
    reset,
    called: (cmd: string): Args[] => calls.filter(([c]) => c === cmd).map(([, a]) => a),
    /** 命令参数里的通道（__CHANNEL__:id 或回调号）对应的回调。 */
    channelOf(value: unknown): (data: unknown) => void {
      const cb = callbacks.get(Number(String(value).replace('__CHANNEL__:', '')))
      if (!cb) throw new Error(`没有通道 ${String(value)}`)
      return cb
    },
    /** 模拟 Rust 发事件。 */
    emit(event: string, payload: unknown): void {
      for (const id of listeners.get(event) ?? []) callbacks.get(id)?.({ event, id, payload })
    },
  }
}
