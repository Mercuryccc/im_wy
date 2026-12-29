/**
 * createClient（连接层交付项）：账号接口、令牌与 WebSocket 的组装。
 *
 * - 访问令牌只在内存；浏览器端刷新令牌在 Cookie im_rt（服务端下发，前端读不到），
 *   桌面端刷新令牌经 runtime.store 保存（应用传入 desktop-store.ts 的 createSecretStore，DPAPI 加密后存本机）；
 * - 页面刷新后内存没有令牌，先调 loadSession() 走刷新（Cookie 有效就免输密码）；
 * - 刷新会换发新 Cookie、旧的立即作废，同一浏览器多标签页必须串行：
 *   有 Web Locks 就加锁，串行后拿到的已是新 Cookie（auth.md「浏览器里的多个页面」）；
 * - 到期前 5 分钟自动刷新；同一浏览器的标签页共用一个会话，一页刷新后其他页手里的访问令牌就作废，所以刷新、登录后
 *   把新令牌用 BroadcastChannel 发给其他页（只在内存里传，不写进存储），同一个人的直接换上，设备 ID 跟着换成本机存储里的；
 * - 浏览器端收到 401/unauthorized 时先刷新再重试，作为兜底；桌面端由调用方决定；
 * - 首次登录强制改密：must_change_password 状态下只允许改密与登出；
 * - 刷新被服务端拒绝才回登录页；连不上服务器时保留刷新令牌，过一会再试（断开服务端后还能看本地历史）；
 * - 退出登录先在本机生效，再通知服务端吊销；连不上时记下“待吊销”，联网后补上。浏览器端的 Cookie 页面删不掉，
 *   所以有这个记号时不凭它恢复登录，同一浏览器的其他标签页也一起退出；
 * - 远程擦除（admin.md「device_wipe」）：收到 device_wipe 推送，或 auth、刷新、登录回 device_wiped 时，
 *   删除本机全部本地数据（options.onWipe）和设备 ID，回登录页，不再重连。
 */
import type { AuthLoginResponse, AuthMeResponse, AuthRole, AuthUser, AuthPasswordPolicy, AuthRefreshResponse, Frame, WSAuthResponse } from '@im/protocol'
import { AuthOtherDevicesMax, CodeRecallExpired, EventMsgSettings } from '@im/protocol'
import { AuthApi, type FetchLike } from './api'
import { AiApi } from './ai-api'
import { ConvApi } from './conv-api'
import { FileApi } from './file-api'
import { OrgApi } from './org-api'
import { ApiError, RestClient } from './rest'
import { SearchApi } from './search-api'
import { NoticeApi } from './notice-api'
import { AppApi } from './app-api'
import { SsoApi } from './sso-api'
import { WorkbenchApi } from './workbench-api'
import { DeviceApi } from './device-api'
import { SpaceApi } from './space-api'
import { createRuntime, type Runtime } from './runtime'
import { RECALL_WINDOW_MS } from './present'
import { WsRequestError, WsTransport, type KickedInfo, type UpgradeInfo, type WsStatus } from './ws'

/** 客户端顶层状态（im.state）；转移规则见 docs/design/降级状态机.md。 */
export type ImState =
  | 'anonymous'
  | 'must-change-password'
  | 'connecting'
  | 'online'
  | 'reconnecting'
  /** 连续 30 秒连不上服务端：桌面端走局域网直连，浏览器端只提示不可达。 */
  | 'degraded'
  /** 桌面端：重新连上了，降级期间的消息还没补传完（新消息已经走服务端）。 */
  | 'resyncing'
  /** 同一设备在别的窗口或标签页建立了新连接，本页已断开，等用户手动重连（reconnect）。 */
  | 'replaced'
  /** 客户端版本低于最低版本，升级前连不上。 */
  | 'upgrade-required'

/** 已连上服务端、可以发请求：补传中也算。 */
export function isConnected(state: ImState): boolean {
  return state === 'online' || state === 'resyncing'
}

const REFRESH_AHEAD_SEC = 300
/** 刷新时连不上服务器，隔多久再试。 */
const REFRESH_RETRY_SEC = 30
/** device_wiped、device_wipe 没带文案时的提示（auth.md 草拟）。 */
const WIPED_TEXT = '本设备的数据已被管理员清除，请重新登录'
/** 远程擦除时本机数据没有删干净（文件被别的程序占着、磁盘满）：见 WIPE_PENDING_KEY。只点关闭是藏到托盘，不算重新打开。 */
const WIPE_FAILED_TEXT = '本机数据没有清干净。请再登录一次，或者右键右下角的托盘图标、点“退出”后重新打开程序，会接着清除'
/** 退出时等服务端吊销的最长时间。 */
const REVOKE_TIMEOUT_MS = 5_000
const DEVICE_ID_KEY = 'im.device_id'
/** 桌面端：本机登录过的账号各自的设备 ID（KnownDevice[]），最近登录的在前。 */
const KNOWN_DEVICES_KEY = 'im.devices'
/** 桌面端：远程擦除开始了、还没删干净的记号。再登录或重新打开程序时，先接着删。 */
const WIPE_PENDING_KEY = 'im.wipe_pending'
/** 同一浏览器的标签页之间传新换到的访问令牌。 */
const TABS_CHANNEL = 'im-session'
const TABS_WAIT_MS = 50
interface SharedTokens {
  user_id: number
  access_token: string
  access_expires_in: number
  /** 换到令牌的时间（本机时间，毫秒）。 */
  at: number
}
/** 浏览器端：本机已退出、服务端还没吊销（值是退出的时间）。 */
const LOGOUT_PENDING_KEY = 'im.logout_pending'
const REFRESH_STORE_KEY = 'im.refresh'
/** 桌面端：上次登录的用户，服务器不可达时启动用。 */
const USER_STORE_KEY = 'im.user'
/** 刷新令牌等这么久没有回应就算连不上：刷新时占着跨标签页的锁，不能一直等。 */
const REFRESH_TIMEOUT_MS = 30_000
/** 启动时等服务器回应这么久，再不行就先用本机缓存进入主界面。 */
const OFFLINE_START_MS = 3000
const DEVICE_PLATFORM = { browser: 'web', tauri: 'windows' } as const

export interface CreateClientOptions {
  runtime?: Runtime
  clientVersion: string
  /** 服务器地址（桌面端由安装包配置，如 https://im.local）；不给时用页面的来源。 */
  serverUrl?: string
  api?: AuthApi
  /** 测试注入。 */
  fetcher?: FetchLike
  socketFactory?: (url: string) => WebSocket
  wsHeartbeatSec?: number
  random?: () => number
  wsUrl?: () => string
  /**
   * 默认 true。为 false 时只调 REST、不建 WebSocket（管理后台：它和聊天页是同一个终端，建了会把聊天页挤下线），
   * 登录后状态就是 online。没有连接就收不到下线通知，改为请求返回 401 unauthorized 时刷新一次令牌再重试，
   * 刷新被拒就清会话并通知 onSessionExpired。
   */
  realtime?: boolean
  /** 远程擦除时删除本机的本地数据（桌面端：本地库、库密钥、令牌、上传记录、WebView 缓存）；没删干净时要抛错，设备 ID 由连接层在删干净以后删。 */
  onWipe?: () => Promise<void>
  /** 这台终端的名称（桌面端：计算机名），登录和建连时上报，供本人和管理员在终端列表里识别。 */
  deviceName?: () => Promise<string>
}

/** auth 帧里上报的直连地址（ws.md「auth」）；参与降级的终端才有。 */
export interface LanInfo {
  lan_addrs: string[]
  p2p_port: number
}

interface StoredUser {
  user: AuthUser
  roles: AuthMeResponse['roles']
}

interface KnownDevice {
  id: string
  /** 用它登录的工号（小写）；升级前留下的还不知道是谁的，为空。 */
  usernames: string[]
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
  /** 本设备被管理员远程擦除：本地数据已删，已回登录页；参数是给用户看的提示。 */
  onWiped(cb: Listener<string>): () => void
  /** 本机已退出，但连不上服务端、会话还没吊销（true）；之后补上了、或重新登录了（false）。 */
  onLogoutPending(cb: Listener<boolean>): () => void
  /** 版本低于最低版本：不再重连，界面按终端类型提示升级（client.md「最低版本」）。 */
  onUpgradeRequired(cb: Listener<UpgradeInfo>): () => void
  /** 被别的窗口或标签页替换后，用户点了“在本页使用”：重新建立连接（另一个页面随之断开）。 */
  reconnect(): void
  /** 立即重试连接服务端（降级横幅的“立即重试”）；正在连或已经连上时什么也不做。 */
  retryNow(): void
  /** 这次断开以后开始过几次重连（“第 N 次”）。 */
  readonly retries: number
  onRetry(cb: Listener<number>): () => void
  /** 直连端口开始或停止监听时更新；下一次 auth 起生效。 */
  setLan(info: LanInfo | undefined): void
  /** 每次认证成功时问一次：返回 true 就进入 resyncing，直到 resyncDone()。 */
  setResyncGate(gate: (() => boolean) | undefined): void
  resyncDone(): void
  /** 本机设备 ID（直连的签名和证书要用）；登录前可能没有。 */
  readonly deviceId: string | undefined
  readonly user: AuthUser | undefined
  /** 本人 /auth/me 的角色（sysadmin、dept_admin；普通用户为空）；登录后与恢复会话时自动填充。 */
  readonly roles: AuthRole[]
  readonly connection: WsStatus | undefined
  readonly api: AuthApi
  /** 其余接口组共用的 REST 入口（/api/v1）；新模块在这里加自己的接口组。 */
  readonly rest: RestClient
  /** 会话与群管理（convs.md）。 */
  readonly convs: ConvApi
  readonly ai: AiApi
  /** 通讯录、个人资料与在线状态（org.md）。 */
  readonly org: OrgApi
  /** 本人的登录设备（个人设置）。 */
  readonly devices: DeviceApi
  /** 搜索消息、文件、公告（search.md）。 */
  readonly search: SearchApi
  /** 文件上传、下载、缩略图与预览、收藏表情（files.md、stickers.md）。 */
  readonly files: FileApi
  /** 文件库接口（空间、目录、历史版本、共享、回收站）。 */
  readonly spaces: SpaceApi
  readonly notices: NoticeApi
  readonly workbench: WorkbenchApi
  readonly apps: AppApi
  /** 统一登录页（sso.md）；与聊天的登录无关。 */
  readonly sso: SsoApi
  login(username: string, password: string): Promise<'ok' | 'must-change-password'>
  /** 凭刷新令牌恢复登录；还没改初始密码的账号要先改密，不建连接。 */
  /** unreachable：没问到服务器（断网、5xx、限流），登录可能还有效；anonymous：确实没有登录。 */
  loadSession(): Promise<'ok' | 'anonymous' | 'unreachable' | 'must-change-password'>
  /** 退出登录：本机立即生效，不会失败；返回时服务端已吊销，或已经转为稍后补上（onLogoutPending）。 */
  logout(): Promise<void>
  changePassword(oldPassword: string, newPassword: string): Promise<void>
  passwordPolicy(): Promise<AuthPasswordPolicy>
  wsRequest(t: string, d?: unknown): Promise<unknown>
  onPush(cb: Listener<Frame>): () => void
  /** 按服务端时钟校正过的当前时间（毫秒）：auth 的 server_time 与本机的偏差；撤回剩余时间用它估算。 */
  serverNow(): number
  /** 撤回时限（毫秒，ws.md）：登记时先给一次现在的，后台改了再给。 */
  onRecallWindow(cb: Listener<number>): () => void
  /** 补发到期的心跳、执行到期的重连：页面隐藏后定时器被节流时，由桌面端 Rust 定时调用。 */
  keepalive(): void
}

export function createClient(options: CreateClientOptions): ImClient {
  const runtime = options.runtime ?? createRuntime()
  const onKickedEvent = emitter<KickedInfo>()
  const onSessionExpiredEvent = emitter<void>()
  const onWipedEvent = emitter<string>()
  const onUpgradeEvent = emitter<UpgradeInfo>()
  const onLogoutPendingEvent = emitter<boolean>()

  let user: AuthUser | undefined
  let mustChange = false
  let accessToken: string | undefined
  let deviceId: string | undefined
  /** 桌面端：本机登录过的各个设备 ID，见 KNOWN_DEVICES_KEY。 */
  let known: KnownDevice[] | undefined
  let deviceName: string | undefined
  const deviceNameReady = options.deviceName?.().then(
    (name) => void (deviceName = name),
    () => {}, // 取不到名称不影响登录
  )
  let refreshTimer: ReturnType<typeof setTimeout> | undefined
  let refreshing: Promise<void> | undefined
  /** 最近一次刷新没问到服务器（断网、5xx、限流），不是被拒绝。 */
  let unreachable = false
  /** 每次清会话加一：刷新的响应回来时对不上，说明已经退出，新令牌不能再用。 */
  let session = 0
  /** 本机时间减服务端时间（毫秒）；auth 成功后更新。 */
  let serverOffsetMs = 0
  let recallWindowMs = RECALL_WINDOW_MS
  const recallWindowEvents = emitter<number>()
  /** auth 响应、msg_settings、recall_expired 里的时限（秒）；没给就沿用原来的。 */
  function setRecallWindow(seconds: unknown): void {
    if (typeof seconds !== 'number' || !(seconds > 0) || seconds * 1000 === recallWindowMs) return
    recallWindowMs = seconds * 1000
    recallWindowEvents.emit(recallWindowMs)
  }
  const roles: AuthRole[] = []

  const getToken = (): string | undefined => accessToken
  const base = `${options.serverUrl?.replace(/\/+$/, '') ?? ''}/api/v1`
  const realtime = options.realtime !== false
  const rest = new RestClient({ base, fetcher: options.fetcher, getToken, ...(runtime.kind === 'browser' ? { onUnauthorized: recover } : {}) })
  const api = options.api ?? new AuthApi({ base: `${base}/auth`, fetcher: options.fetcher, getToken })

  const stateEvents = emitter<ImState>()
  let stateValue: ImState = 'anonymous'
  function setState(state: ImState): void {
    if (stateValue !== state) {
      stateValue = state
      stateEvents.emit(state)
    }
  }

  // ---- 令牌与设备 ----

  /** 浏览器端另按账号各存一份：先后用两个账号时，各自沿用自己的终端。 */
  const deviceKeyOf = (username: string): string => `${DEVICE_ID_KEY}.${username.trim().toLowerCase()}`

  function persistDeviceId(id: string, usernames: string[]): void {
    deviceId = id
    if (runtime.kind === 'tauri') {
      void runtime.store.set(DEVICE_ID_KEY, id)
      rememberDevice(id, usernames)
    } else for (const key of [DEVICE_ID_KEY, ...usernames.map(deviceKeyOf)]) localStorage.setItem(key, id)
  }

  /** 浏览器端：各标签页共用设备 ID，别的页登录后可能换了，每次都先看本机存储：先找这个账号的，再找最近登录的，都没有才用内存里的。 */
  function sharedDeviceId(username: string | undefined): string | undefined {
    if (runtime.kind !== 'browser') return deviceId
    const own = username ? localStorage.getItem(deviceKeyOf(username)) : null
    return (deviceId = own ?? localStorage.getItem(DEVICE_ID_KEY) ?? deviceId)
  }

  /** 浏览器端换到令牌后，给本账号也存一份：升级前就登录着、登录期间改了工号的人还没有。 */
  function keepDeviceId(id: string | undefined, username: string): void {
    try {
      if (id) localStorage.setItem(deviceKeyOf(username), id)
    } catch {
      // 存储写满了：不影响换令牌
    }
  }

  async function loadDeviceId(username?: string): Promise<string | undefined> {
    if (runtime.kind === 'browser') return sharedDeviceId(username)
    deviceId ??= (await runtime.store.get(DEVICE_ID_KEY)) as string | undefined
    if (!known) {
      const saved = await runtime.store.get(KNOWN_DEVICES_KEY)
      known = Array.isArray(saved) ? (saved as KnownDevice[]) : []
      if (deviceId && !known.some((d) => d.id === deviceId)) known.unshift({ id: deviceId, usernames: [] }) // 升级前只存了最后一个
    }
    const own = username?.trim().toLowerCase()
    return known.find((d) => own && d.usernames.includes(own))?.id ?? deviceId
  }

  /** 桌面端：记下这个设备 ID 是谁的。换账号登录时各用各的，不再每换一次多出一个终端。 */
  function rememberDevice(id: string, usernames: string[]): void {
    const names = [...new Set(usernames.map((n) => n.trim().toLowerCase()))]
    const before = JSON.stringify(known)
    // 工号换了人用的，以后算新的这个；原来那个设备 ID 仍要留着，它可能被远程擦除
    const others = (known ?? []).filter((d) => d.id !== id).map((d) => ({ ...d, usernames: d.usernames.filter((n) => !names.includes(n)) }))
    known = [{ id, usernames: names }, ...others].slice(0, AuthOtherDevicesMax + 1)
    if (JSON.stringify(known) !== before) void runtime.store.set(KNOWN_DEVICES_KEY, known)
  }

  /** 桌面端：本机存着的别的账号的设备 ID。其中有一个被远程擦除，谁来登录、刷新都要先清数据，所以都报给服务端。 */
  function otherDeviceIds(id: string | undefined): string[] | undefined {
    const ids = (known ?? []).filter((d) => d.id !== id).map((d) => d.id)
    return ids.length ? ids.slice(0, AuthOtherDevicesMax) : undefined
  }

  async function persistRefreshToken(token: string | undefined): Promise<void> {
    if (runtime.kind !== 'tauri') return // 浏览器端在 Cookie 里，前端不接触
    if (token && deviceId) await runtime.store.set(REFRESH_STORE_KEY, { refresh_token: token, device_id: deviceId })
    else await runtime.store.set(REFRESH_STORE_KEY, undefined)
  }

  /** at：令牌是什么时候换到的（本机时间）。 */
  function setTokens(res: { access_token: string; access_expires_in: number; refresh_token?: string }, at = Date.now()): void {
    accessToken = res.access_token
    tokenAt = at
    if (refreshTimer) clearTimeout(refreshTimer)
    const passed = Math.max(Date.now() - at, 0)
    refreshTimer = setTimeout(() => void doRefresh(), Math.max((res.access_expires_in - REFRESH_AHEAD_SEC) * 1000 - passed, 1000))
    if (res.refresh_token) void persistRefreshToken(res.refresh_token)
  }

  // ---- 同一浏览器的其他标签页（聊天页、管理后台） ----

  let tokenAt = 0
  const tabs = runtime.kind === 'browser' && typeof BroadcastChannel === 'function' ? new BroadcastChannel(TABS_CHANNEL) : undefined

  function shareTokens(userId: number, res: { access_token: string; access_expires_in: number }, at: number): void {
    tabs?.postMessage({ user_id: userId, access_token: res.access_token, access_expires_in: res.access_expires_in, at } satisfies SharedTokens)
  }

  if (tabs) {
    tabs.onmessage = (e: MessageEvent<SharedTokens>) => {
      // 换了人登录的不接；自己后来又换过的，晚到的旧令牌也不接
      if (!user || e.data.user_id !== user.id || e.data.at <= tokenAt) return
      sharedDeviceId(user.username) // 重连时设备 ID 要和令牌是同一个会话的
      setTokens(e.data, e.data.at)
    }
  }

  function clearSession(): void {
    session += 1
    user = undefined
    mustChange = false
    offlineStart = false
    accessToken = undefined
    roles.length = 0
    serverOffsetMs = 0
    if (refreshTimer) clearTimeout(refreshTimer)
    refreshTimer = undefined
    transport.stop()
    void persistRefreshToken(undefined)
    if (runtime.kind === 'tauri') void runtime.store.set(USER_STORE_KEY, undefined)
    setState('anonymous')
  }

  let wiping: Promise<void> | undefined

  /**
   * 删除本机的本地数据，删干净了再删设备 ID（已作废，下次登录由服务端发新的）；返回有没有删干净。
   * 没删干净时设备 ID 留着，再登录还会收到 device_wiped，再删一次；桌面端另留记号，不靠服务端也会接着删。
   */
  async function eraseLocal(): Promise<boolean> {
    transport.stop()
    const mark = async () => {
      if (runtime.kind === 'tauri') await runtime.store.set(WIPE_PENDING_KEY, true).catch(() => undefined)
    }
    await mark() // 先记下：删到一半程序被关掉，断着网重新打开也不能凭缓存进去
    try {
      await options.onWipe?.()
      const wiped = deviceId
      deviceId = undefined
      known = []
      if (runtime.kind === 'tauri') for (const k of [DEVICE_ID_KEY, KNOWN_DEVICES_KEY, REFRESH_STORE_KEY, USER_STORE_KEY, WIPE_PENDING_KEY]) await runtime.store.set(k, undefined)
      else {
        // 共用的和账号自己的都要删，留下一份就会一直带着作废的登录；别的账号的终端没有被擦除，不动
        const keys = Array.from({ length: localStorage.length }, (_, i) => localStorage.key(i)!)
        for (const k of keys) if ((k === DEVICE_ID_KEY || k.startsWith(`${DEVICE_ID_KEY}.`)) && localStorage.getItem(k) === wiped) localStorage.removeItem(k)
      }
      return true
    } catch (e) {
      console.error('远程擦除时删除本地数据失败', e)
      await mark() // 磁盘满时开头那次写不进去，删掉一些以后再写一次
      return false
    }
  }

  /** 远程擦除：删本地数据 → 清会话回登录页 → 通知界面提示。 */
  function wipeDevice(msg: string | undefined): Promise<void> {
    wiping ??= (async () => {
      const clean = await eraseLocal()
      clearSession()
      onWipedEvent.emit(clean ? msg || WIPED_TEXT : WIPE_FAILED_TEXT)
    })().finally(() => (wiping = undefined))
    return wiping
  }

  function isWiped(e: unknown): e is ApiError {
    return e instanceof ApiError && e.code === 'device_wiped'
  }

  /** 服务端明确拒绝了这次刷新（4xx，超时和限流除外）；其余（连不上、5xx）算暂时失败。 */
  function refreshRejected(e: unknown): boolean {
    return e instanceof ApiError && e.status >= 400 && e.status < 500 && e.status !== 408 && e.status !== 429
  }

  /** 会换 Cookie 的请求（刷新、登录、退出）在同一浏览器的多个标签页之间串行（auth.md）。 */
  async function withLock(fn: (queued: boolean) => Promise<void>): Promise<void> {
    const locks = (navigator as Navigator & { locks?: LockManager }).locks
    if (!locks) return fn(false)
    const free = await locks.request('im-refresh', { ifAvailable: true }, async (lock) => {
      if (lock) await fn(false)
      return !!lock
    })
    if (!free) await locks.request('im-refresh', () => fn(true))
  }

  // ---- 退出登录后吊销服务端的会话 ----

  /** 待吊销的访问令牌：只在内存，吊销后丢掉。 */
  let revokeToken: string | undefined
  /** 浏览器端：补吊销时凭 Cookie 换出来、还没退掉的令牌。 */
  let revokeSwapped: string | undefined
  /** 桌面端用缓存进入后没连上服务器就退出：没有访问令牌，留着刷新令牌，连上后换一个再退出。 */
  let revokeRefresh: StoredRefresh | undefined
  let revoking: Promise<void> | undefined
  let revokeTimer: ReturnType<typeof setTimeout> | undefined
  let pendingShown = false
  /** 浏览器端：记号写不进本机存储（已满或被禁用），只记在内存里。 */
  let pendingInMemory = false

  // 本机存储随时可能读写失败，不能因此退不出去：写不进去就记在内存，本页照样补吊销，只是刷新页面后记号会丢

  function markLogout(): void {
    if (runtime.kind !== 'browser') return
    try {
      localStorage.setItem(LOGOUT_PENDING_KEY, String(Date.now()))
    } catch {
      pendingInMemory = true
    }
  }

  function unmarkLogout(): void {
    pendingInMemory = false
    if (runtime.kind !== 'browser') return
    try {
      localStorage.removeItem(LOGOUT_PENDING_KEY)
    } catch {
      // 存储被禁用时记号也读不出来，不用管
    }
  }

  function logoutPending(): boolean {
    if (runtime.kind !== 'browser') return revokeToken !== undefined || revokeRefresh !== undefined
    if (pendingInMemory) return true
    try {
      return localStorage.getItem(LOGOUT_PENDING_KEY) !== null
    } catch {
      return false
    }
  }

  function showPending(pending: boolean): void {
    if (pendingShown === pending) return
    pendingShown = pending
    onLogoutPendingEvent.emit(pending)
  }

  const retryRevoke = (): void => void revokeSession()

  function stopRevoke(): void {
    if (revokeTimer) clearTimeout(revokeTimer)
    revokeTimer = undefined
    globalThis.removeEventListener?.('online', retryRevoke)
  }

  function endLogout(): void {
    revokeToken = undefined
    revokeSwapped = undefined
    revokeRefresh = undefined
    unmarkLogout()
    stopRevoke()
    showPending(false)
  }

  /** 只用手里的令牌吊销，不带 Cookie：Cookie 可能已经是新登录的人的。令牌早已换掉、会话已经没了的，服务端什么都不做。 */
  async function revokeHeld(signal?: AbortSignal): Promise<void> {
    // 同时发：一个没成不能耽误另一个。登录时调用的没有下一次，依次发的话前一个失败，后一个就漏了
    await Promise.all(
      [revokeSwapped, revokeToken].map(async (token) => {
        if (!token) return
        await api.logout(token, signal, true).catch((e: unknown) => {
          if (!refreshRejected(e)) throw e
        })
      }),
    )
  }

  /** 吊销已在本机退出的会话；连不上就每 30 秒、以及网络恢复时再试。不抛错。 */
  function revokeSession(): Promise<void> {
    revoking ??= (async () => {
      stopRevoke()
      const abort = new AbortController()
      let timer: ReturnType<typeof setTimeout> | undefined
      try {
        await withLock(async () => {
          timer = setTimeout(() => abort.abort(), REVOKE_TIMEOUT_MS)
          // 别的标签页已经补上，或又登录了：那边退的是 Cookie 的会话，不一定是本人的
          if (!logoutPending()) return revokeHeld(abort.signal)
          const own = revokeToken
          let token = own
          if (runtime.kind === 'browser') {
            // 内存里的令牌可能没有（刷新过页面）或已被别的标签页换掉：凭 Cookie 换一个再退出
            try {
              token = revokeSwapped = (await api.refresh(undefined, abort.signal)).access_token
            } catch (e) {
              if (isWiped(e)) return wipeDevice(e.msg)
              // 没有被明确拒绝就算这次没成：手里的令牌可能早已换掉，只退它会清掉 Cookie，剩下的会话就没法补了
              if (!refreshRejected(e)) throw e
            }
          }
          if (!token && revokeRefresh) {
            token = revokeToken = (await api.refresh({ ...revokeRefresh, other_device_ids: otherDeviceIds(revokeRefresh.device_id) }, abort.signal)).access_token
            revokeRefresh = undefined // 换过一次就作废了
          }
          if (token) await api.logout(token, abort.signal)
          // Cookie 可能已经是另一个账号的（在后台换了人登录）：本人的会话也要吊销。退出接口会清 Cookie，所以放在后面
          if (own && own !== token) await api.logout(own, abort.signal)
        })
        endLogout()
      } catch (e) {
        if (isWiped(e)) {
          await wipeDevice(e.msg)
          return endLogout()
        }
        if (refreshRejected(e)) return endLogout() // 会话早就没了
        revokeTimer = setTimeout(retryRevoke, REFRESH_RETRY_SEC * 1000)
        globalThis.addEventListener?.('online', retryRevoke)
        showPending(true)
      } finally {
        if (timer) clearTimeout(timer)
      }
    })().finally(() => (revoking = undefined))
    return revoking
  }

  if (runtime.kind === 'browser') {
    // 别的标签页退出了登录：共用一个 Cookie，这里也退出
    globalThis.addEventListener?.('storage', (e: StorageEvent) => {
      if (e.key !== LOGOUT_PENDING_KEY || e.newValue === null || !accessToken) return
      const own = accessToken
      clearSession()
      // 这一页可能是另一个账号，那一页吊销不到。不带 Cookie：它晚到时，那边可能又登录了
      void api.logout(own, undefined, true).catch(() => {})
    })
  }

  /** 浏览器端：凭 Cookie 换新令牌，并查清楚是谁的（别的标签页可能换了人登录）。查不出来按暂时失败处理，会话还在。 */
  async function refreshByCookie(signal: AbortSignal): Promise<{ res: AuthRefreshResponse; me: AuthMeResponse }> {
    for (let left = 2; ; left -= 1) {
      const res = await api.refresh(undefined, signal)
      try {
        return { res, me: await api.me(signal, res.access_token) }
      } catch (e) {
        if (isWiped(e)) throw e
        // 刚换到就作废：浏览器不支持加锁时，别的标签页同时也在换。错开一点再来
        if (!left || !(e instanceof ApiError && e.code === 'unauthorized')) throw new Error('换到了令牌，但没查到是谁的', { cause: e })
        await new Promise((r) => setTimeout(r, 50 + Math.random() * 200))
      }
    }
  }

  /** 刷新令牌。 */
  function doRefresh(): Promise<void> {
    if (refreshing) return refreshing
    const current = session
    const before = accessToken
    const abort = new AbortController()
    unreachable = false
    refreshing = (async () => {
      let timer: ReturnType<typeof setTimeout> | undefined
      try {
        await withLock(async (queued) => {
          // 排队等过锁：前面那一页多半刚换好令牌，广播可能还在路上，等一下，别又换一次把它的作废
          if (queued && tabs && before) await new Promise((r) => setTimeout(r, TABS_WAIT_MS))
          if (logoutPending()) throw new ApiError(401, 'unauthorized', '已退出登录')
          if (current === session && accessToken !== before) return // 等锁的时候，别的标签页已经换好发过来了，或又登录了
          const desktop = runtime.kind === 'tauri'
          const stored = desktop ? ((await runtime.store.get(REFRESH_STORE_KEY)) as StoredRefresh | undefined) : undefined
          timer = setTimeout(() => abort.abort(), REFRESH_TIMEOUT_MS)
          if (!desktop) {
            const { res, me } = await refreshByCookie(abort.signal)
            if (current !== session) return // 刷新途中退出了：revokeSession 会凭 Cookie 再换一个来吊销
            if (user && user.id !== me.id) return expire()
            const at = Date.now()
            keepDeviceId(sharedDeviceId(me.username), me.username)
            if (!user) applyMe(me)
            setTokens(res, at)
            return shareTokens(me.id, res, at)
          }
          const res = await api.refresh({ refresh_token: stored?.refresh_token, device_id: stored?.device_id, other_device_ids: otherDeviceIds(stored?.device_id) }, abort.signal)
          if (current === session) setTokens(res)
          else if (revokeToken) revokeToken = res.access_token // 刷新途中退出了：要吊销的是新令牌
        })
      } catch (e) {
        if (current !== session && !isWiped(e)) return
        if (isWiped(e)) {
          await wipeDevice(e.msg)
        } else if (refreshRejected(e)) {
          expire()
        } else if (!user) {
          unreachable = true // 启动时恢复会话又连不上：保留刷新令牌，留在登录页，下次启动再试
        } else {
          // 连不上服务器：保留刷新令牌，界面保持登录，过一会再试
          if (refreshTimer) clearTimeout(refreshTimer)
          refreshTimer = setTimeout(() => void doRefresh(), REFRESH_RETRY_SEC * 1000)
        }
      } finally {
        if (timer) clearTimeout(timer)
        refreshing = undefined
      }
    })()
    return refreshing
  }

  /** 会话确实没了：清掉，回登录页。 */
  function expire(): void {
    clearSession()
    onSessionExpiredEvent.emit()
  }

  /** 浏览器端请求返回 401：换新令牌，返回能不能重试。同时失败的几个请求只刷新一次。 */
  async function recover(used: string | undefined): Promise<boolean> {
    const current = session
    if (!user) return false
    if (accessToken !== used) return true // 这次请求发出后令牌已经换过
    await doRefresh()
    // 被拒绝、换了人登录的已经清掉会话；连不上服务器时令牌没换，保留会话
    return current === session && accessToken !== used
  }

  // ---- WebSocket ----

  function wsUrl(): string {
    if (options.wsUrl) return options.wsUrl()
    if (options.serverUrl) return rest.resolveUrl('/ws').replace(/^http/i, 'ws')
    const protocol = typeof location !== 'undefined' && location.protocol === 'https:' ? 'wss' : 'ws'
    return `${protocol}://${typeof location !== 'undefined' ? location.host : '127.0.0.1:8080'}/ws`
  }

  /** 用本机缓存进入的：上线后再取一次本人的资料和角色。 */
  let offlineStart = false
  let lan: LanInfo | undefined
  let resyncGate: (() => boolean) | undefined
  let resyncing = false
  const retryEvents = emitter<number>()

  const transport = new WsTransport({
    url: wsUrl,
    authFrame: (): Frame => {
      const d: Record<string, unknown> = {
        token: accessToken,
        device_id: deviceId,
        client_version: options.clientVersion,
        ...(deviceName ? { device_name: deviceName } : {}),
        ...lan,
      }
      return { t: 'auth', d }
    },
    socketFactory: options.socketFactory,
    heartbeatSec: options.wsHeartbeatSec,
    random: options.random,
    onPush: (frame) => {
      const d = frame.d as { kind?: string; msg?: string; recall_window?: number } | undefined
      if (frame.t === 'event.push' && d?.kind === 'device_wipe') void wipeDevice(d.msg)
      if (frame.t === 'event.push' && d?.kind === EventMsgSettings) setRecallWindow(d.recall_window)
      pushEvents.emit(frame)
    },
    onWiped: (msg) => void wipeDevice(msg),
    onUpgradeRequired: (info) => onUpgradeEvent.emit(info),
    onKicked: (info) => {
      clearSession()
      onKickedEvent.emit(info)
    },
    onReady: (d) => {
      const auth = d as Partial<WSAuthResponse> | undefined
      const serverTime = auth?.server_time
      const parsed = serverTime ? Date.parse(serverTime) : Number.NaN
      if (!Number.isNaN(parsed)) serverOffsetMs = Date.now() - parsed
      setRecallWindow(auth?.recall_window)
    },
    onAuthFailed: async () => {
      // 被拒说明令牌过期或已吊销：刷新一次（浏览器端凭 Cookie），拿到新令牌再连；刷新失败 doRefresh 回登录页
      await doRefresh()
      return accessToken !== undefined || (offlineStart && !!user)
    },
    beforeAuth: () => (accessToken ? undefined : doRefresh().then(() => accessToken !== undefined)),
    onStatus: (status) => {
      if (status === 'online' && offlineStart) {
        offlineStart = false
        void loadRoles()
      }
      resyncing = status === 'online' && !!resyncGate?.()
      syncWsState()
    },
    onRetry: (count) => retryEvents.emit(count),
  })

  const pushEvents = emitter<Frame>()

  let wsStatus: WsStatus | undefined
  function syncWsState(): void {
    wsStatus = transport.status
    if (!user) return setState('anonymous')
    if (mustChange) return setState('must-change-password')
    if (!realtime) return setState('online')
    if (!wsStatus || wsStatus === 'connecting') return setState('connecting')
    setState(resyncing ? 'resyncing' : wsStatus)
  }

  function connectWs(): void {
    if (!accessToken && !offlineStart) return
    if (realtime && !mustChange) transport.start()
    syncWsState()
  }

  const outcome = (): 'ok' | 'must-change-password' => (mustChange ? 'must-change-password' : 'ok')

  // ---- 对外接口 ----

  const client: ImClient = {
    get state(): ImState {
      return stateValue
    },
    onStateChange: (cb) => stateEvents.on(cb),
    onKicked: (cb) => onKickedEvent.on(cb),
    onSessionExpired: (cb) => onSessionExpiredEvent.on(cb),
    onWiped: (cb) => onWipedEvent.on(cb),
    onUpgradeRequired: (cb) => onUpgradeEvent.on(cb),
    onLogoutPending: (cb) => onLogoutPendingEvent.on(cb),
    reconnect() {
      if (stateValue === 'replaced') connectWs()
    },
    retryNow: () => transport.retryNow(),
    get retries(): number {
      return transport.retries
    },
    onRetry: (cb) => retryEvents.on(cb),
    setLan(info) {
      lan = info
    },
    setResyncGate(gate) {
      resyncGate = gate
    },
    resyncDone() {
      if (!resyncing) return
      resyncing = false
      syncWsState()
    },
    get deviceId(): string | undefined {
      return deviceId
    },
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
    ai: new AiApi(rest),
    org: new OrgApi(rest),
    devices: new DeviceApi(rest),
    search: new SearchApi(rest),
    files: new FileApi(rest),
    spaces: new SpaceApi(rest),
    notices: new NoticeApi(rest),
    workbench: new WorkbenchApi(rest),
    apps: new AppApi(rest),
    sso: new SsoApi(rest, async (work) => {
      // 聊天上次退出还没吊销：先补上，免得以后补的时候把这次建立的单点登录会话也结束掉。
      // 要在进锁之前做完（它自己也要拿这把锁）；登录成功后不去掉记号：聊天的会话还在，没补上的以后还要补
      if (logoutPending()) await revokeSession()
      await withLock(work)
    }),

    async login(username, password) {
      const platform = DEVICE_PLATFORM[runtime.kind]
      if (logoutPending()) await revokeSession() // 上次退出还没吊销：先补上，免得之后把这次登录的 Cookie 清掉
      await deviceNameReady
      if (wiping) await wiping
      // 上次没删干净的先删完：登录进去以后再删，删掉的就是新数据了
      if (runtime.kind === 'tauri' && (await runtime.store.get(WIPE_PENDING_KEY)) && !(await eraseLocal())) throw new ApiError(403, 'device_wiped', WIPE_FAILED_TEXT, {})
      let res!: AuthLoginResponse
      try {
        await withLock(async () => {
          const id = await loadDeviceId(username) // 在锁内读和存：别的标签页刚登录过就沿用它得到的设备 ID，不再多出一个终端
          const others = otherDeviceIds(id)
          const device = { platform, ...(id ? { id } : {}), ...(deviceName ? { name: deviceName } : {}), ...(others ? { other_ids: others } : {}) }
          res = await api.login({ username, password, device })
          persistDeviceId(res.device_id, [username, res.user.username])
          void revokeHeld().catch(() => {}) // 登录前没补上的：上一个人的会话还在，提示一去掉就没人管了。不等它，免得拖慢登录
          endLogout()
          shareTokens(res.user.id, res, Date.now())
        })
      } catch (e) {
        // 带着已被擦除的设备 ID 登录：先删本地数据和设备 ID，再把错误交给登录页显示；再点登录就拿新设备 ID，没删干净的再删一次
        if (isWiped(e) && !(await eraseLocal())) throw new ApiError(e.status, e.code, WIPE_FAILED_TEXT, e.details)
        throw e
      }
      applyLogin(res)
      if (mustChange) {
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
      if (logoutPending()) {
        await revokeSession()
        return 'anonymous'
      }
      if (desktop && (await runtime.store.get(WIPE_PENDING_KEY))) {
        await wipeDevice(undefined)
        return 'anonymous'
      }
      // 连接 auth 帧要带登录时拿到的设备 ID（ws.md：须与令牌绑定的设备一致），页面刷新后从本机取回
      await loadDeviceId()
      await deviceNameReady
      const stored = desktop ? ((await runtime.store.get(REFRESH_STORE_KEY)) as StoredRefresh | undefined) : undefined
      if (!desktop && accessToken) return outcome()
      if (desktop && !stored) return 'anonymous'
      const cached = desktop ? ((await runtime.store.get(USER_STORE_KEY)) as StoredUser | undefined) : undefined
      const current = session
      const restored = (async () => {
        await doRefresh()
        if (!accessToken || user) return // 没换到令牌，或者已经用缓存进入了
        const me = await api.me()
        if (current === session && !user) applyMe(me)
      })()
      if (!cached) await restored
      else {
        // 连不上（不是被拒绝）或迟迟没有回应：先用本机缓存进入，之后照常重连，恢复后先刷新令牌再认证
        await Promise.race([restored.catch(() => undefined), new Promise((r) => setTimeout(r, OFFLINE_START_MS))])
        if (wiping) await wiping // 正在远程擦除，不能凭缓存进去
        if (current === session && !user) {
          offlineStart = true
          user = cached.user
          roles.splice(0, roles.length, ...cached.roles)
        }
      }
      if (!user) return unreachable ? 'unreachable' : 'anonymous'
      connectWs()
      return outcome()
    },

    async logout() {
      const token = accessToken
      if (!token && offlineStart) revokeRefresh = (await runtime.store.get(REFRESH_STORE_KEY)) as StoredRefresh | undefined
      if (!token && !revokeRefresh) return clearSession()
      revokeToken = token
      markLogout()
      clearSession()
      await revokeSession()
    },

    async changePassword(oldPassword, newPassword) {
      await api.changePassword({ old_password: oldPassword, new_password: newPassword })
      mustChange = false
      if (user) {
        void loadRoles()
        connectWs()
      }
      syncWsState()
    },

    passwordPolicy: () => api.passwordPolicy(),

    wsRequest: (t, d) =>
      transport.request(t, d).catch((e: unknown) => {
        if (e instanceof WsRequestError && e.code === CodeRecallExpired) setRecallWindow(e.details?.limit_seconds)
        throw e
      }),
    onPush: (cb) => pushEvents.on(cb),

    serverNow: () => Date.now() - serverOffsetMs,
    onRecallWindow: (cb) => {
      cb(recallWindowMs)
      return recallWindowEvents.on(cb)
    },
    keepalive: () => transport.keepalive(),
  }

  function applyLogin(res: AuthLoginResponse): void {
    user = res.user
    mustChange = res.must_change_password
    setTokens(res)
  }

  function applyMe(me: AuthMeResponse): void {
    user = { id: me.id, username: me.username, display_name: me.display_name }
    mustChange = me.must_change_password
    roles.splice(0, roles.length, ...me.roles)
    if (runtime.kind === 'tauri' && deviceId) rememberDevice(deviceId, [me.username]) // 升级前就登录着、登录期间改了工号的
    if (mustChange) return // 改密以前不能用本机缓存直接进主界面
    if (runtime.kind === 'tauri') void runtime.store.set(USER_STORE_KEY, { user, roles: me.roles } satisfies StoredUser)
  }

  /** 取 /auth/me 的角色（登录响应里没有）；失败不影响登录，只是不显示“管理后台”入口。 */
  async function loadRoles(): Promise<void> {
    const current = session
    try {
      const me = await api.me()
      if (current === session) applyMe(me)
    } catch {
      /* 忽略 */
    }
  }

  return client
}
