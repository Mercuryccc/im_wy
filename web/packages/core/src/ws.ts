/**
 * WebSocket 传输（连接层交付项）：行为以 docs/api/ws.md 与 docs/api/stub.md 为准。
 *
 * - auth 必须是连接后的第一帧；10 秒内未认证服务端以 4001 断开；
 * - 客户端每 25 秒发一次 ping（服务端 60 秒收不到帧断开）；
 * - 重连间隔 1、2、3、5、5… 秒，每次加随机抖动；连续 30 秒连不上进入降级（仍保持重试）；
 *   30 秒从第一次断开算起，收到服务端可达的证据才清零（docs/design/降级状态机.md §1.2）；
 * - 心跳 5 秒没有回音就当连接已断（断电、拔网线时收不到关闭通知），一次建连最多等 10 秒；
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
  /** 连上后、发 auth 之前：没有令牌时返回一个先去刷新的 Promise，得到 false 就断开按间隔重连；有令牌时返回 undefined。 */
  beforeAuth?: () => Promise<boolean> | undefined
  /** 状态变化回调（connecting/online/reconnecting/degraded）。 */
  onStatus: (status: WsStatus) => void
  /** 又开始一次重连：参数是这次断开以后的第几次。 */
  onRetry?: (count: number) => void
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
const CONNECT_TIMEOUT_MS = 10_000
const PONG_TIMEOUT_MS = 5_000
const DEGRADED_AFTER_MS = 30_000
/** 发现连接早就断了时，进入降级前至少再给这么久重连。 */
const DEGRADED_GRACE_MS = 5_000
/** 比预定时间晚这么多，说明电脑睡眠过：重新计时，免得一唤醒就进降级。 */
const SLEPT_MS = 60_000
/** 服务端主动给的关闭码：说明它是通的，不计入 30 秒（1001 是停机，不算）。 */
const REACHABLE_CODES = new Set([1009, 1011, 4000, 4001, 4003, 4008, 4009, 4010])

export class WsTransport {
  private readonly options: WsTransportOptions
  private socket?: WebSocket
  private nextId = 1
  private readonly pending = new Map<number, PendingEntry>()
  private heartbeatTimer?: ReturnType<typeof setInterval>
  private reconnectTimer?: ReturnType<typeof setTimeout>
  private connectTimer?: ReturnType<typeof setTimeout>
  private pongTimer?: ReturnType<typeof setTimeout>
  private degradedTimer?: ReturnType<typeof setTimeout>
  /** 连不上服务端时进入降级的时间；没有断开、或刚收到过服务端的响应时为 undefined。 */
  private degradeAt?: number
  /** 预定的重连时间（keepalive 用）。 */
  private reconnectAt = 0
  /** 最近一次往服务端发帧的时间：服务端 60 秒收不到任何帧就断开，任何帧都算心跳。 */
  private lastSentAt = 0
  /** 最近一次收到帧的时间。 */
  private lastRecvAt = 0
  /** 还没有回音的心跳是什么时候发的。 */
  private pingAt?: number
  private attempt = 0
  /** 这次断开以后开始过几次重连。 */
  private retryCount = 0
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

  /** 这次断开以后开始过几次重连（界面的“第 N 次”）；连上后是 0。 */
  get retries(): number {
    return this.retryCount
  }

  start(): void {
    this.stopped = false
    this.authRejects = 0
    this.attempt = 0
    this.retryCount = 0
    if (this.statusValue === 'degraded') this.statusValue = 'connecting'
    this.clearReconnect()
    this.markReachable()
    this.markDown()
    this.connect()
  }

  /** 立即重试：不等间隔，马上重连一次；正在连、已经连上或不该重连时什么也不做。 */
  retryNow(): void {
    if (this.stopped || !this.reconnectTimer) return
    this.clearReconnect()
    this.connect(true)
  }

  stop(): void {
    this.stopped = true
    this.clearSocketTimers()
    this.clearReconnect()
    this.markReachable()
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

  /** 补发到期的心跳（离上次发帧已满一个心跳间隔）；重连、降级的时间到了还没执行就立即执行。 */
  keepalive(now = Date.now()): void {
    if (this.stopped) return
    const socket = this.socket
    if (socket && socket.readyState === 1 && this.statusValue === 'online') {
      if (this.pingAt !== undefined && now - this.pingAt >= PONG_TIMEOUT_MS) this.lostSilently(socket, now)
      else if (now - this.lastSentAt >= (this.options.heartbeatSec ?? 25) * 1000) this.ping(socket, now)
    } else {
      this.checkDegrade(now)
      if (this.reconnectTimer && now >= this.reconnectAt) {
        this.clearReconnect()
        this.connect(true)
      }
    }
  }

  private ping(socket: WebSocket, now = Date.now()): void {
    if (this.pingAt === undefined) {
      this.pingAt = now
      this.pongTimer = setTimeout(() => this.lostSilently(socket), PONG_TIMEOUT_MS)
    }
    this.send(socket, { t: 'ping' }, now)
  }

  /** 心跳没有回音：对方断电或网络断开，收不到关闭通知。从最后一次收到帧开始算断开。 */
  private lostSilently(socket: WebSocket, now = Date.now()): void {
    if (this.socket !== socket) return
    const slept = now - this.lastRecvAt > SLEPT_MS
    this.abandon(socket, slept ? now : this.lastRecvAt)
  }

  /** 不等关闭通知，直接丢掉这条连接，再用 next 重连（默认按间隔）。 */
  private abandon(socket: WebSocket, since = Date.now(), code?: number, next = () => this.scheduleReconnect()): void {
    if (this.socket !== socket) return
    this.socket = undefined
    this.clearSocketTimers()
    this.rejectPending(new Error('连接已关闭'))
    try {
      socket.close(code)
    } catch {
      /* 已关闭时 close 可能抛错，忽略 */
    }
    if (this.stopped) return
    this.markDown(since)
    next()
  }

  /** 未认证：先刷新令牌，成功则带新令牌重连；连续被拒（比如设备号不符）改按间隔重连。 */
  private authRejected(refreshed: Promise<boolean>): void {
    this.authRejects += 1
    const first = this.authRejects === 1
    void refreshed.then((canRetry) => {
      if (!canRetry || this.stopped) return
      if (first) {
        this.attempt = 0
        this.connect()
      } else this.scheduleReconnect()
    })
  }

  /** 和服务端断开了：开始数 30 秒（已经在数就不动，重连失败多少次都不重来）。 */
  private markDown(since = Date.now()): void {
    if (this.degradeAt !== undefined) return
    const now = Date.now()
    this.degradeAt = Math.max(since + DEGRADED_AFTER_MS, now + DEGRADED_GRACE_MS)
    this.armDegrade(now)
  }

  /** 收到服务端的响应：它是通的，30 秒重新数。 */
  private markReachable(): void {
    this.degradeAt = undefined
    if (this.degradedTimer) clearTimeout(this.degradedTimer)
    this.degradedTimer = undefined
  }

  private armDegrade(now: number): void {
    if (this.degradedTimer) clearTimeout(this.degradedTimer)
    this.degradedTimer = setTimeout(() => this.checkDegrade(), Math.max(this.degradeAt! - now, 0))
  }

  private checkDegrade(now = Date.now()): void {
    if (this.stopped || this.degradeAt === undefined) return
    if (this.statusValue !== 'connecting' && this.statusValue !== 'reconnecting') return
    // 等的时候系统对时把时钟往回拨了：按剩下的时间重新定时（往回拨得再多也不超过 30 秒）
    if (now < this.degradeAt) {
      this.degradeAt = Math.min(this.degradeAt, now + DEGRADED_AFTER_MS)
      return this.armDegrade(now)
    }
    if (now - this.degradeAt > SLEPT_MS) {
      this.degradeAt = now + DEGRADED_AFTER_MS
      return this.armDegrade(now)
    }
    this.setStatus('degraded')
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

  /** 只属于当前这条连接的定时器；降级的计时不在内，断开、重连都不能碰它。 */
  private clearSocketTimers(): void {
    if (this.heartbeatTimer) clearInterval(this.heartbeatTimer)
    if (this.connectTimer) clearTimeout(this.connectTimer)
    if (this.pongTimer) clearTimeout(this.pongTimer)
    this.heartbeatTimer = undefined
    this.connectTimer = undefined
    this.pongTimer = undefined
    this.pingAt = undefined
  }

  private clearReconnect(): void {
    if (this.reconnectTimer) clearTimeout(this.reconnectTimer)
    this.reconnectTimer = undefined
  }

  private connect(retry = false): void {
    if (this.stopped) return
    // 降级后一直是 degraded，直到连上：重试不改状态
    if (this.statusValue !== 'degraded') this.setStatus(this.attempt === 0 ? 'connecting' : 'reconnecting')
    if (retry) {
      this.retryCount += 1
      this.options.onRetry?.(this.retryCount)
    }
    const socket = (this.options.socketFactory ?? ((url) => new WebSocket(url)))(this.options.url())
    this.socket = socket
    this.connectTimer = setTimeout(() => {
      if (socket.readyState === 0) this.abandon(socket)
    }, CONNECT_TIMEOUT_MS)

    socket.onopen = () => {
      if (this.socket !== socket) return
      const token = this.options.beforeAuth?.()
      if (!token) return authenticate()
      void token.then((ok) => {
        if (this.socket !== socket) return
        if (ok) authenticate()
        else this.abandon(socket)
      })
    }

    const authenticate = (): void => {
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
        // 服务端没有响应，刷新令牌也可能等不到结果：最多再等 10 秒就重连
        const giveUp = new Promise<boolean>((resolve) => setTimeout(() => resolve(true), AUTH_TIMEOUT_MS))
        this.abandon(socket, Date.now() - AUTH_TIMEOUT_MS, 4001, () => this.authRejected(Promise.race([this.options.onAuthFailed(), giveUp])))
      }, AUTH_TIMEOUT_MS)
      this.pending.set(id, entry)
      this.send(socket, { ...this.options.authFrame(), id })
    }

    socket.onmessage = (event: MessageEvent) => {
      if (this.socket !== socket) return
      this.lastRecvAt = Date.now()
      this.pingAt = undefined
      if (this.pongTimer) clearTimeout(this.pongTimer)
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
        if (pending.auth) this.markReachable()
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
      this.clearSocketTimers()
      this.socket = undefined
      this.rejectPending(new Error('连接已关闭'))
      if (REACHABLE_CODES.has(event.code)) this.markReachable()
      if (this.stopped || this.statusValue === 'upgrade-required') return

      switch (event.code) {
        case 4003: // 被强制下线：kicked 推送已回调，不重连
          return
        case 4009: // 被同设备新连接替换：不重连，两个页面才不会互相抢
          return this.setStatus('replaced')
        case 4010: // 正常会先收到 client_upgrade_required，这里兜底
          return this.requireUpgrade({})
        case 4001:
          return this.authRejected(this.options.onAuthFailed())
        default: // 1001/4000/4008 及异常断开：按间隔重连
          if (!REACHABLE_CODES.has(event.code)) this.markDown()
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
    if (this.statusValue === 'online') this.setStatus('reconnecting')
    const sec = BACKOFF_SEC[Math.min(this.attempt, BACKOFF_SEC.length - 1)] ?? 5
    this.attempt += 1
    const jitter = Math.floor((this.options.random ?? Math.random)() * 400)
    const delay = sec * 1000 + jitter
    this.reconnectAt = Date.now() + delay
    this.clearReconnect()
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = undefined
      this.connect(true)
    }, delay)
  }

  private onAuthOk(): void {
    this.attempt = 0
    this.retryCount = 0
    this.authRejects = 0
    this.clearSocketTimers()
    this.setStatus('online')
    const sec = this.options.heartbeatSec ?? 25
    this.heartbeatTimer = setInterval(() => {
      const socket = this.socket
      if (socket && socket.readyState === 1) this.ping(socket)
    }, sec * 1000)
  }
}
