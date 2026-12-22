/**
 * WebSocket 传输（连接层交付项）：行为以 docs/api/ws.md 与 docs/api/stub.md 为准。
 *
 * - auth 必须是连接后的第一帧；10 秒内未认证服务端以 4001 断开；
 * - 客户端每 25 秒发一次 ping（服务端 60 秒收不到帧断开）；
 * - 重连间隔 1、2、3、5、5… 秒，每次加随机抖动；连续 30 秒连不上进入降级
 *   （仍保持重试），补传完成后切回 online 由 im-core-sync 负责（resyncing）；
 * - 关闭码：1001/4000/4008 按间隔重连；4001 先刷新令牌再重连（连续被拒改按间隔）；
 *   4003 被强制下线（先收到 kicked 推送），不重连；4009 被新连接替换（replaced）、4010 版本过低
 *   （upgrade-required），都不自动重连，由界面提示；replaced 可以再调 start() 手动连上；
 * - keepalive()：页面隐藏后定时器会被浏览器节流（长时间隐藏最小 1 分钟一次），桌面端由 Rust 定时叫它，
 *   补发到期的心跳、执行到期的重连（「托盘常驻、通知与开机自启」）。
 */
import type { Frame, WSKickedEvent } from '@im/protocol'

export type WsStatus = 'connecting' | 'online' | 'reconnecting' | 'degraded' | 'replaced' | 'upgrade-required'

/** 版本过低时服务端给的信息（client.md「最低版本」）；只收到关闭码时为空。 */
export interface UpgradeInfo {
  min_version?: string
  latest_version?: string
  /** 最新安装包地址；浏览器端没有。 */
  download_url?: string
}

/** 请求帧被服务端拒绝：携带错误码（发送队列按码分类是否可重试）。 */
export class WsRequestError extends Error {
  readonly code: string
  readonly details?: Record<string, unknown>

  constructor(code: string, msg: string, details?: Record<string, unknown>) {
    super(msg)
    this.name = 'WsRequestError'
    this.code = code
    this.details = details
  }
}

export interface KickedInfo {
  /** 下线原因：kicked 推送的 reason（same_platform_login、admin 等）。 */
  code: string
  msg: string
}

interface PendingEntry {
  resolve: (v: unknown) => void
  reject: (e: Error) => void
  timer?: ReturnType<typeof setTimeout>
  auth?: boolean
}

export interface WsTransportOptions {
  /** 每次建连时取 WebSocket 地址（相对路径经开发代理到接口桩）。 */
  url: () => string
  /** 每次建连取 auth 帧内容（不含 id）；令牌可能已刷新，所以做成函数。 */
  authFrame: () => Frame
  /** 收到推送帧（非 res）时回调；kicked 推送会先回调 onKicked。 */
  onPush: (frame: Frame) => void
  /** 收到 kicked 推送（随后服务端以 4003 断开）。 */
  onKicked: (info: KickedInfo) => void
  /** auth 回 device_wiped（本终端离线时被远程擦除，随后服务端以 4003 断开）。 */
  onWiped?: (msg: string) => void
  /** 版本低于最低版本（client_upgrade_required 或 4010）：不再重连。 */
  onUpgradeRequired?: (info: UpgradeInfo) => void
  /** 4001 时尝试刷新令牌；返回 true 表示带新令牌重连，false 停止（回登录页）。 */
  onAuthFailed: () => Promise<boolean>
  /** 状态变化回调（connecting/online/reconnecting/degraded）。 */
  onStatus: (status: WsStatus) => void
  /** auth 成功（res d 含 user_id、server_time、ping_interval、idle_timeout）。 */
  onReady?: (d: unknown) => void
  /** 测试注入；默认浏览器 WebSocket。 */
  socketFactory?: (url: string) => WebSocket
  /** 心跳间隔秒（ws.md：25）。 */
  heartbeatSec?: number
  /** 随机数注入（抖动用），默认 Math.random。 */
  random?: () => number
}

const BACKOFF_SEC = [1, 2, 3, 5, 5]
const AUTH_TIMEOUT_MS = 10_000
const DEGRADED_AFTER_MS = 30_000

export class WsTransport {
  private readonly options: WsTransportOptions
  private socket?: WebSocket
  private nextId = 1
  private readonly pending = new Map<number, PendingEntry>()
  private heartbeatTimer?: ReturnType<typeof setInterval>
  private reconnectTimer?: ReturnType<typeof setTimeout>
  private degradedTimer?: ReturnType<typeof setTimeout>
  /** 预定的重连时间（keepalive 用）。 */
  private reconnectAt = 0
  /** 最近一次往服务端发帧的时间：服务端 60 秒收不到任何帧就断开，任何帧都算心跳。 */
  private lastSentAt = 0
  private attempt = 0
  /** 上次 online 之后连续被 4001 拒绝的次数：第一次刷新令牌后立即重连，再被拒就按间隔重连，免得空转。 */
  private authRejects = 0
  private stopped = false
  private statusValue: WsStatus = 'connecting'

  constructor(options: WsTransportOptions) {
    this.options = options
  }

  get status(): WsStatus {
    return this.statusValue
  }

  start(): void {
    this.stopped = false
    this.authRejects = 0
    this.connect()
  }

  stop(): void {
    this.stopped = true
    this.clearTimers()
    const socket = this.socket
    this.socket = undefined
    this.rejectPending(new Error('连接已关闭'))
    if (socket && socket.readyState <= 1) {
      try {
        socket.close(1000)
      } catch {
        /* 已关闭时 close 可能抛错，忽略 */
      }
    }
  }

  /** 发送请求帧并等待对应 res；未在线时直接抛错（发送排队由 im-core-sync 负责）。 */
  request(t: string, d?: unknown, timeoutMs = 15_000): Promise<unknown> {
    const socket = this.socket
    if (!socket || this.statusValue !== 'online') {
      return Promise.reject(new Error('连接未就绪'))
    }
    const id = this.nextId++
    return new Promise((resolve, reject) => {
      const entry: PendingEntry = {
        resolve: (v) => {
          clearTimeout(entry.timer)
          resolve(v)
        },
        reject: (e) => {
          clearTimeout(entry.timer)
          reject(e)
        },
      }
      entry.timer = setTimeout(() => {
        this.pending.delete(id)
        reject(new Error('请求超时'))
      }, timeoutMs)
      this.pending.set(id, entry)
      this.send(socket, { t, id, d })
    })
  }

  /** 补发到期的心跳（离上次发帧已满一个心跳间隔）；重连时间到了还没重连就立即重连。 */
  keepalive(now = Date.now()): void {
    if (this.stopped) return
    const socket = this.socket
    if (socket && socket.readyState === 1 && this.statusValue === 'online') {
      if (now - this.lastSentAt >= (this.options.heartbeatSec ?? 25) * 1000) this.send(socket, { t: 'ping' }, now)
    } else if (this.reconnectTimer && now >= this.reconnectAt) {
      clearTimeout(this.reconnectTimer)
      this.reconnectTimer = undefined
      this.connect()
    }
  }

  private send(socket: WebSocket, frame: unknown, now = Date.now()): void {
    socket.send(JSON.stringify(frame))
    this.lastSentAt = now
  }

  private setStatus(status: WsStatus): void {
    if (this.statusValue !== status) {
      this.statusValue = status
      this.options.onStatus(status)
    }
  }

  private rejectPending(error: Error): void {
    for (const [, p] of this.pending) p.reject(error)
    this.pending.clear()
  }

  private clearTimers(): void {
    if (this.heartbeatTimer) clearInterval(this.heartbeatTimer)
    if (this.reconnectTimer) clearTimeout(this.reconnectTimer)
    if (this.degradedTimer) clearTimeout(this.degradedTimer)
    this.heartbeatTimer = undefined
    this.reconnectTimer = undefined
    this.degradedTimer = undefined
  }

  private connect(): void {
    if (this.stopped) return
    this.setStatus(this.attempt === 0 && this.statusValue !== 'degraded' ? 'connecting' : 'reconnecting')
    // 30 秒还到不了 online 就进入降级（重试不停止）
    this.degradedTimer = setTimeout(() => {
      if (this.statusValue !== 'online') this.setStatus('degraded')
    }, DEGRADED_AFTER_MS)
    const socket = (this.options.socketFactory ?? ((url) => new WebSocket(url)))(this.options.url())
    this.socket = socket

    socket.onopen = () => {
      // auth 必须是第一帧；走同一个 id 关联通道等 res
      const id = this.nextId++
      const entry: PendingEntry = {
        auth: true,
        resolve: () => {
          clearTimeout(entry.timer) // 成功后撤掉超时：留着的话 10 秒后会把正常的连接关掉再重连
          this.onAuthOk()
        },
        reject: (e) => {
          // auth 被拒：服务端随后以 4001 关闭，走 onclose 分支刷新重连；device_wiped 随后以 4003 关闭，不重连
          if (!(e instanceof WsRequestError)) return
          if (e.code === 'device_wiped') this.options.onWiped?.(e.message)
          if (e.code === 'client_upgrade_required') this.requireUpgrade(e.details ?? {})
        },
      }
      entry.timer = setTimeout(() => {
        this.pending.delete(id)
        socket.close(4001)
      }, AUTH_TIMEOUT_MS)
      this.pending.set(id, entry)
      this.send(socket, { ...this.options.authFrame(), id })
    }

    socket.onmessage = (event: MessageEvent) => {
      let frame: Frame & { ok?: boolean; err?: { code: string; msg: string; details?: Record<string, unknown> } }
      try {
        frame = JSON.parse(String(event.data))
      } catch {
        return // 非法帧服务端会主动断开（4000），这里忽略
      }
      if (frame.t === 'res' && typeof frame.id === 'number') {
        const pending = this.pending.get(frame.id)
        if (!pending) return
        this.pending.delete(frame.id)
        if (frame.ok) {
          pending.resolve(frame.d)
          if (pending.auth) this.options.onReady?.(frame.d)
        } else pending.reject(new WsRequestError(frame.err?.code ?? 'internal', frame.err?.msg ?? '请求失败', frame.err?.details))
        return
      }
      const d = frame.d as Partial<WSKickedEvent> | undefined
      if (d?.kind === 'kicked') {
        this.options.onKicked({ code: d.reason ?? 'admin', msg: d.msg ?? '' })
      }
      this.options.onPush(frame)
    }

    socket.onclose = (event: CloseEvent) => {
      if (this.socket !== socket) return // 已经换了新连接（改密后重连），旧连接晚到的关闭不管
      this.clearTimers()
      this.socket = undefined
      this.rejectPending(new Error('连接已关闭'))
      if (this.stopped || this.statusValue === 'upgrade-required') return

      switch (event.code) {
        case 4003: // 被强制下线：kicked 推送已回调，不重连
          return
        case 4009: // 被同设备新连接替换：不重连，两个页面才不会互相抢
          return this.setStatus('replaced')
        case 4010: // 正常会先收到 client_upgrade_required，这里兜底
          return this.requireUpgrade({})
        case 4001: {
          // 未认证：先刷新令牌，成功则带新令牌重连；连续被拒（比如设备号不符）改按间隔重连
          this.authRejects += 1
          const first = this.authRejects === 1
          void this.options.onAuthFailed().then((canRetry) => {
            if (!canRetry || this.stopped) return
            if (first) {
              this.attempt = 0
              this.connect()
            } else this.scheduleReconnect()
          })
          return
        }
        default: // 1001/4000/4008 及异常断开：按间隔重连
          this.scheduleReconnect()
      }
    }

    socket.onerror = () => {
      /* 错误细节随后以 close 事件到来，这里不处理 */
    }
  }

  private requireUpgrade(info: UpgradeInfo): void {
    this.setStatus('upgrade-required')
    this.options.onUpgradeRequired?.(info)
  }

  private scheduleReconnect(): void {
    const sec = BACKOFF_SEC[Math.min(this.attempt, BACKOFF_SEC.length - 1)] ?? 5
    this.attempt += 1
    const jitter = Math.floor((this.options.random ?? Math.random)() * 400)
    const delay = sec * 1000 + jitter
    this.reconnectAt = Date.now() + delay
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = undefined
      this.connect()
    }, delay)
  }

  private onAuthOk(): void {
    this.attempt = 0
    this.authRejects = 0
    this.clearTimers()
    this.setStatus('online')
    const sec = this.options.heartbeatSec ?? 25
    this.heartbeatTimer = setInterval(() => {
      const socket = this.socket
      if (socket && socket.readyState === 1) this.send(socket, { t: 'ping' })
    }, sec * 1000)
  }
}
