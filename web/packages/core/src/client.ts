/**
 * createClient（连接层交付项）：账号接口、令牌与 WebSocket 的组装。
 *
 * - 访问令牌只在内存；浏览器端刷新令牌在 Cookie im_rt（服务端下发，前端读不到），
 *   桌面端刷新令牌经 runtime.store 保存（im-desktop-store 换 SQLCipher + DPAPI）；
 * - 页面刷新后内存没有令牌，先调 loadSession() 走刷新（Cookie 有效就免输密码）；
 * - 刷新会换发新 Cookie、旧的立即作废，同一浏览器多标签页必须串行：
 *   有 Web Locks 就加锁，串行后拿到的已是新 Cookie（auth.md「浏览器里的多个页面」）；
 * - 到期前 5 分钟自动刷新；401/unauthorized 时先刷新一次再重试由调用方决定；
 * - 首次登录强制改密：must_change_password 状态下只允许改密与登出。
 */
import type { AuthLoginResponse, AuthRole, AuthUser, AuthPasswordPolicy, Frame, WSAuthResponse } from '@im/protocol'
import { AuthApi, type FetchLike } from './api'
import { ConvApi } from './conv-api'
import { FileApi } from './file-api'
import { OrgApi } from './org-api'
import { ApiError, RestClient } from './rest'
import { SearchApi } from './search-api'
import { createRuntime, type Runtime } from './runtime'
import { WsTransport, type KickedInfo, type WsStatus } from './ws'

/** 客户端顶层状态（im.state）；resyncing 由 im-core-sync 接入后使用。 */
export type ImState =
  | 'anonymous'
  | 'must-change-password'
  | 'connecting'
  | 'online'
  | 'reconnecting'
  | 'degraded'
  | 'resyncing'

const REFRESH_AHEAD_SEC = 300
const DEVICE_ID_KEY = 'im.device_id'
const REFRESH_STORE_KEY = 'im.refresh'
const DEVICE_PLATFORM = { browser: 'web', tauri: 'windows' } as const

export interface CreateClientOptions {
  runtime?: Runtime
  clientVersion: string
  api?: AuthApi
  /** 测试注入。 */
  fetcher?: FetchLike
  socketFactory?: (url: string) => WebSocket
  wsHeartbeatSec?: number
  random?: () => number
  wsUrl?: () => string
}

interface StoredRefresh {
  refresh_token: string
  device_id: string
}

type Listener<T> = (value: T) => void

function emitter<T>() {
  const listeners = new Set<Listener<T>>()
  return {
    on(cb: Listener<T>): () => void {
      listeners.add(cb)
      return () => listeners.delete(cb)
    },
    emit(value: T): void {
      for (const cb of [...listeners]) cb(value)
    },
  }
}

export interface ImClient {
  readonly state: ImState
  onStateChange(cb: Listener<ImState>): () => void
  /** 被强制下线（kicked）：UI 据此提示原因并回登录页。 */
  onKicked(cb: Listener<KickedInfo>): () => void
  /** 会话失效（刷新失败/盗用吊销）：UI 回登录页。 */
  onSessionExpired(cb: Listener<void>): () => void
  readonly user: AuthUser | undefined
  /** 本人 /auth/me 的角色（sysadmin、dept_admin；普通用户为空）；登录后与恢复会话时自动填充。 */
  readonly roles: AuthRole[]
  readonly connection: WsStatus | undefined
  readonly api: AuthApi
  /** 其余接口组共用的 REST 入口（/api/v1）；新模块在这里加自己的接口组。 */
  readonly rest: RestClient
  /** 会话与群管理（convs.md）。 */
  readonly convs: ConvApi
  /** 通讯录、个人资料与在线状态（org.md）。 */
  readonly org: OrgApi
  /** 搜索消息、文件、公告（search.md）。 */
  readonly search: SearchApi
  /** 文件上传、下载、缩略图与预览、收藏表情（files.md、stickers.md）。 */
  readonly files: FileApi
  login(username: string, password: string): Promise<'ok' | 'must-change-password'>
  loadSession(): Promise<'ok' | 'anonymous'>
  logout(): Promise<void>
  changePassword(oldPassword: string, newPassword: string): Promise<void>
  passwordPolicy(): Promise<AuthPasswordPolicy>
  wsRequest(t: string, d?: unknown): Promise<unknown>
  onPush(cb: Listener<Frame>): () => void
  /** 按服务端时钟校正过的当前时间（毫秒）：auth 的 server_time 与本机的偏差；撤回剩余时间用它估算。 */
  serverNow(): number
}

export function createClient(options: CreateClientOptions): ImClient {
  const runtime = options.runtime ?? createRuntime()
  const onKickedEvent = emitter<KickedInfo>()
  const onSessionExpiredEvent = emitter<void>()

  let user: AuthUser | undefined
  let mustChange = false
  let accessToken: string | undefined
  let deviceId: string | undefined
  let refreshTimer: ReturnType<typeof setTimeout> | undefined
  let refreshing: Promise<void> | undefined
  /** 本机时间减服务端时间（毫秒）；auth 成功后更新。 */
  let serverOffsetMs = 0
  const roles: AuthRole[] = []

  const getToken = (): string | undefined => accessToken
  const rest = new RestClient({ fetcher: options.fetcher, getToken })
  const api = options.api ?? new AuthApi({ fetcher: options.fetcher, getToken })

  const stateEvents = emitter<ImState>()
  let stateValue: ImState = 'anonymous'
  function setState(state: ImState): void {
    if (stateValue !== state) {
      stateValue = state
      stateEvents.emit(state)
    }
  }

  // ---- 令牌与设备 ----

  function persistDeviceId(id: string): void {
    deviceId = id
    if (runtime.kind === 'tauri') void runtime.store.set(DEVICE_ID_KEY, id)
    else localStorage.setItem(DEVICE_ID_KEY, id)
  }

  async function loadDeviceId(): Promise<string | undefined> {
    if (deviceId) return deviceId
    if (runtime.kind === 'tauri') deviceId = (await runtime.store.get(DEVICE_ID_KEY)) as string | undefined
    else deviceId = localStorage.getItem(DEVICE_ID_KEY) ?? undefined
    return deviceId
  }

  async function persistRefreshToken(token: string | undefined): Promise<void> {
    if (runtime.kind !== 'tauri') return // 浏览器端在 Cookie 里，前端不接触
    if (token && deviceId) await runtime.store.set(REFRESH_STORE_KEY, { refresh_token: token, device_id: deviceId })
    else await runtime.store.set(REFRESH_STORE_KEY, undefined)
  }

  function setTokens(res: { access_token: string; access_expires_in: number; refresh_token?: string }): void {
    accessToken = res.access_token
    if (refreshTimer) clearTimeout(refreshTimer)
    refreshTimer = setTimeout(() => void doRefresh(), Math.max((res.access_expires_in - REFRESH_AHEAD_SEC) * 1000, 1000))
    if (res.refresh_token) void persistRefreshToken(res.refresh_token)
  }

  function clearSession(): void {
    user = undefined
    mustChange = false
    accessToken = undefined
    roles.length = 0
    serverOffsetMs = 0
    if (refreshTimer) clearTimeout(refreshTimer)
    refreshTimer = undefined
    transport.stop()
    void persistRefreshToken(undefined)
    setState('anonymous')
  }

  /** 刷新令牌；同一浏览器多标签页经 Web Locks 串行（auth.md）。 */
  function doRefresh(): Promise<void> {
    if (refreshing) return refreshing
    refreshing = (async () => {
      try {
        const withLock = async (fn: () => Promise<void>): Promise<void> => {
          const locks = (navigator as Navigator & { locks?: { request<R>(name: string, fn: () => Promise<R>): Promise<R> } }).locks
          if (locks) await locks.request('im-refresh', fn)
          else await fn()
        }
        await withLock(async () => {
          const desktop = runtime.kind === 'tauri'
          const stored = desktop ? ((await runtime.store.get(REFRESH_STORE_KEY)) as StoredRefresh | undefined) : undefined
          const res = await api.refresh(desktop ? { refresh_token: stored?.refresh_token, device_id: stored?.device_id } : undefined)
          setTokens(res)
        })
      } catch {
        clearSession()
        onSessionExpiredEvent.emit()
      } finally {
        refreshing = undefined
      }
    })()
    return refreshing
  }

  // ---- WebSocket ----

  function wsUrl(): string {
    if (options.wsUrl) return options.wsUrl()
    const protocol = typeof location !== 'undefined' && location.protocol === 'https:' ? 'wss' : 'ws'
    return `${protocol}://${typeof location !== 'undefined' ? location.host : '127.0.0.1:8080'}/ws`
  }

  const transport = new WsTransport({
    url: wsUrl,
    authFrame: (): Frame => {
      const d: Record<string, unknown> = {
        token: accessToken,
        device_id: deviceId,
        client_version: options.clientVersion,
      }
      return { t: 'auth', d }
    },
    socketFactory: options.socketFactory,
    heartbeatSec: options.wsHeartbeatSec,
    random: options.random,
    onPush: (frame) => pushEvents.emit(frame),
    onKicked: (info) => {
      clearSession()
      onKickedEvent.emit(info)
    },
    onReady: (d) => {
      const serverTime = (d as Partial<WSAuthResponse> | undefined)?.server_time
      const parsed = serverTime ? Date.parse(serverTime) : Number.NaN
      if (!Number.isNaN(parsed)) serverOffsetMs = Date.now() - parsed
    },
    onAuthFailed: async () => {
      // 被拒说明令牌过期或已吊销：刷新一次（浏览器端凭 Cookie），拿到新令牌再连；刷新失败 doRefresh 回登录页
      await doRefresh()
      return accessToken !== undefined
    },
    onStatus: () => syncWsState(),
  })

  const pushEvents = emitter<Frame>()

  let wsStatus: WsStatus | undefined
  function syncWsState(): void {
    wsStatus = transport.status
    if (!user) return setState('anonymous')
    if (mustChange) return setState('must-change-password')
    if (!wsStatus || wsStatus === 'connecting') return setState('connecting')
    if (wsStatus === 'online') return setState('online')
    if (wsStatus === 'degraded') return setState('degraded')
    return setState('reconnecting')
  }

  function connectWs(): void {
    if (!accessToken) return
    transport.start()
    syncWsState()
  }

  // ---- 对外接口 ----

  const client: ImClient = {
    get state(): ImState {
      return stateValue
    },
    onStateChange: (cb) => stateEvents.on(cb),
    onKicked: (cb) => onKickedEvent.on(cb),
    onSessionExpired: (cb) => onSessionExpiredEvent.on(cb),
    get user(): AuthUser | undefined {
      return user
    },
    get connection(): WsStatus | undefined {
      return wsStatus
    },
    roles,
    api,
    rest,
    convs: new ConvApi(rest),
    org: new OrgApi(rest),
    search: new SearchApi(rest),
    files: new FileApi(rest),

    async login(username, password) {
      const platform = DEVICE_PLATFORM[runtime.kind]
      const id = await loadDeviceId()
      const res = await api.login({
        username,
        password,
        device: { platform, ...(id ? { id } : {}) },
      })
      applyLogin(res)
      if (res.must_change_password) {
        mustChange = true
        setState('must-change-password')
        return 'must-change-password'
      }
      void loadRoles()
      connectWs()
      return 'ok'
    },

    /** 页面刷新后调用：浏览器端凭 Cookie 刷新拿新令牌；无效则保持 anonymous。 */
    async loadSession() {
      const desktop = runtime.kind === 'tauri'
      // 连接 auth 帧要带登录时拿到的设备 ID（ws.md：须与令牌绑定的设备一致），页面刷新后从本机取回
      await loadDeviceId()
      const stored = desktop ? ((await runtime.store.get(REFRESH_STORE_KEY)) as StoredRefresh | undefined) : undefined
      if (!desktop && accessToken) return 'ok'
      if (desktop && !stored) return 'anonymous'
      await doRefresh()
      if (!accessToken || !user) {
        // 刷新成功但还没有用户信息（页面刷新后 user 为空）→ 拉 me
        if (accessToken) {
          const me = await api.me()
          user = { id: me.id, username: me.username, display_name: me.display_name }
          roles.splice(0, roles.length, ...me.roles)
          connectWs()
          return 'ok'
        }
        return 'anonymous'
      }
      const me = await api.me()
      user = { id: me.id, username: me.username, display_name: me.display_name }
      roles.splice(0, roles.length, ...me.roles)
      connectWs()
      return 'ok'
    },

    async logout() {
      try {
        await api.logout()
      } catch (e) {
        // 令牌已失效也继续本地登出（服务端 204 或 401 都视为已登出）
        if (!(e instanceof ApiError)) throw e
      }
      clearSession()
    },

    async changePassword(oldPassword, newPassword) {
      await api.changePassword({ old_password: oldPassword, new_password: newPassword })
      mustChange = false
      if (user) connectWs()
      syncWsState()
    },

    passwordPolicy: () => api.passwordPolicy(),

    wsRequest: (t, d) => transport.request(t, d),
    onPush: (cb) => pushEvents.on(cb),

    serverNow: () => Date.now() - serverOffsetMs,
  }

  function applyLogin(res: AuthLoginResponse): void {
    user = res.user
    mustChange = res.must_change_password
    persistDeviceId(res.device_id)
    setTokens(res)
  }

  /** 取 /auth/me 的角色（登录响应里没有）；失败不影响登录，只是不显示“管理后台”入口。 */
  async function loadRoles(): Promise<void> {
    try {
      const me = await api.me()
      roles.splice(0, roles.length, ...me.roles)
    } catch {
      /* 忽略 */
    }
  }

  return client
}
