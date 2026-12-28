/**
 * 联调用的终端：和应用一样只用 @im/core 的 createClient、SyncEngine，换掉的只有环境——
 * 地址、Cookie、localStorage，以及可以切断的网络（link.ts）。
 */
import { AsyncLocalStorage } from 'node:async_hooks'
import { afterAll, inject } from 'vitest'
import { createClient, createRuntime, SyncEngine, type ImClient, type KickedInfo, type Runtime, type StoredMessage, type SyncEngineOptions } from '../src/index'
import { ACCOUNTS, type AccountKey } from './accounts'
import { Link } from './link'

export { ACCOUNTS, DEPTS } from './accounts'

/** 一个浏览器的本地存储和 Cookie；页面刷新后还在。 */
export class Profile {
  storage = new Map<string, string>()
  cookies = new Map<string, { value: string; path: string; attrs: string[] }>()

  copy(): Profile {
    const p = new Profile()
    p.storage = new Map(this.storage)
    p.cookies = new Map(this.cookies)
    return p
  }

  /** 按 Cookie 的 Path 决定带不带（Secure 对本机地址不拦，同浏览器）。 */
  cookieHeader(pathname: string): string {
    return [...this.cookies]
      .filter(([, c]) => pathname === c.path || pathname.startsWith(c.path.replace(/\/?$/, '/')))
      .map(([name, c]) => `${name}=${c.value}`)
      .join('; ')
  }

  save(res: Response): void {
    for (const line of res.headers.getSetCookie()) {
      const [pair = '', ...attrs] = line.split(/;\s*/)
      const eq = pair.indexOf('=')
      const name = pair.slice(0, eq)
      const attr = (key: string): string | undefined =>
        attrs.find((a) => a.toLowerCase().startsWith(`${key}=`))?.slice(key.length + 1)
      if (Number(attr('max-age') ?? 1) <= 0) this.cookies.delete(name)
      else this.cookies.set(name, { value: pair.slice(eq + 1), path: attr('path') ?? '/', attrs: attrs.map((a) => a.toLowerCase()) })
    }
  }
}

// 连接层直接用全局 localStorage：按异步上下文分给各个浏览器
const current = new AsyncLocalStorage<Profile>()
// 连接层会容忍存储出错，所以用错地方时除了抛错还要记下来，最后按失败处理
const misused: Error[] = []
const storageOf = (): Map<string, string> => {
  const p = current.getStore()
  if (p) return p.storage
  const e = new Error('localStorage 只能在 Terminal 的方法里用')
  misused.push(e)
  throw e
}
Object.defineProperty(globalThis, 'localStorage', {
  configurable: true,
  value: {
    getItem: (k: string) => storageOf().get(k) ?? null,
    setItem: (k: string, v: string) => void storageOf().set(k, v),
    removeItem: (k: string) => void storageOf().delete(k),
  },
})

/** 标签页之间的广播只在同一个浏览器里：Node 自带的会发给全部终端。 */
class ProfileChannel {
  private static readonly peers = new Map<Profile | undefined, Set<ProfileChannel>>()
  private readonly profile = current.getStore()
  onmessage?: (e: { data: unknown }) => void

  constructor() {
    const peers = ProfileChannel.peers.get(this.profile) ?? new Set()
    ProfileChannel.peers.set(this.profile, peers.add(this))
  }

  postMessage(data: unknown): void {
    for (const c of ProfileChannel.peers.get(this.profile)!) if (c !== this) setTimeout(() => c.onmessage?.({ data }), 1)
  }
}
Object.defineProperty(globalThis, 'BroadcastChannel', { configurable: true, value: ProfileChannel })

const opened = new Set<Terminal>()
afterAll(async () => {
  for (const t of [...opened]) await t.close()
  if (misused[0]) throw misused[0]
})

/** 一个打开着的浏览器页面，或桌面端程序。 */
export class Terminal {
  readonly client: ImClient
  readonly engine: SyncEngine
  readonly requests: Array<{ method: string; path: string; status: number }> = []
  readonly kicked: KickedInfo[] = []
  /** 收到的事件（event.push），按先后。 */
  readonly events: Array<{ kind: string } & Record<string, unknown>> = []
  /** 问文件库的提问怎么发，由用例接上（应用里是 web/apps/client/src/im/ai.ts 的 askKb）。 */
  askKb?: SyncEngineOptions['askKb']
  expired = 0

  private constructor(
    readonly link: Link,
    readonly profile: Profile,
    readonly runtime: Runtime,
  ) {
    this.client = current.run(profile, () =>
      createClient({
        runtime,
        clientVersion: '1.0.0',
        fetcher: this.fetch,
        wsUrl: () => `ws://127.0.0.1:${link.port}/ws`,
      }),
    )
    this.engine = new SyncEngine({ client: this.client, fetchConversation: (id) => this.client.convs.get(id), askKb: (msg) => this.askKb!(msg) })
    this.client.onPush((f) => {
      if (f.t === 'event.push') this.events.push(f.d as { kind: string })
    })
    this.client.onKicked((info) => this.kicked.push(info))
    this.client.onSessionExpired(() => (this.expired += 1))
    opened.add(this)
  }

  static async browser(profile = new Profile(), port = inject('serverPort')): Promise<Terminal> {
    return new Terminal(await Link.open(port), profile, { ...createRuntime(), kind: 'browser' })
  }

  /** 桌面端：刷新令牌在 store 里。传入另一个终端的 store 就是重启程序。 */
  static async desktop(store = createRuntime().store, port = inject('serverPort')): Promise<Terminal> {
    return new Terminal(await Link.open(port), new Profile(), { ...createRuntime(), kind: 'tauri', store })
  }

  readonly fetch = async (input: string, init: RequestInit = {}): Promise<Response> => {
    const url = new URL(input, `http://127.0.0.1:${this.link.port}`)
    const headers = new Headers(init.headers)
    const cookie = this.profile.cookieHeader(url.pathname)
    if (cookie) headers.set('Cookie', cookie)
    const res = await fetch(url, { ...init, headers })
    this.profile.save(res)
    this.requests.push({ method: init.method ?? 'GET', path: url.pathname, status: res.status })
    return res
  }

  /** 固定的测试账号写名字；用例里新建的人员写工号。 */
  login(who: AccountKey | { no: string }, password = inject('password')): Promise<'ok' | 'must-change-password'> {
    return current.run(this.profile, () => this.client.login(typeof who === 'string' ? ACCOUNTS[who].username : who.no, password))
  }

  loadSession(): ReturnType<ImClient['loadSession']> {
    return current.run(this.profile, () => this.client.loadSession())
  }

  logout(): Promise<void> {
    return current.run(this.profile, () => this.client.logout())
  }

  online(): Promise<unknown> {
    return until('连接在线', () => this.client.state === 'online')
  }

  /** 登录、连上、开始同步。 */
  async ready(who: AccountKey | { no: string }, password?: string): Promise<this> {
    await this.login(who, password)
    this.engine.start()
    await this.online()
    await this.engine.reconcile()
    return this
  }

  messages(convId: number): Promise<StoredMessage[]> {
    return this.engine.listMessages(convId)
  }

  /** 等到会话里出现这条消息。 */
  received(convId: number, msgId: string): Promise<StoredMessage> {
    return until(`收到消息 ${msgId}`, async () => (await this.messages(convId)).find((m) => m.id === msgId && m.seq !== undefined))
  }

  sendText(convId: number, text: string): Promise<string> {
    return this.engine.sendMessage(convId, 'text', { text })
  }

  /** 关掉页面或程序（先退出登录，不占下一个用例的终端名额）。 */
  async close(): Promise<void> {
    opened.delete(this)
    this.engine.stop()
    if (this.client.user) await this.logout()
    await this.link.close()
  }
}

/** 反复检查直到有结果；超时按失败处理，错误里写明在等什么。 */
export async function until<T>(what: string, check: () => T | Promise<T>, timeoutMs = 10_000): Promise<NonNullable<T>> {
  const deadline = Date.now() + timeoutMs
  for (;;) {
    const value = await check()
    if (value) return value as NonNullable<T>
    if (Date.now() > deadline) throw new Error(`${timeoutMs / 1000} 秒内没有等到：${what}`)
    await new Promise((r) => setTimeout(r, 20))
  }
}

/** 取出 Promise 的错误；没有出错时测试失败。 */
export async function failure(p: Promise<unknown>): Promise<{ name: string; code?: string; status?: number; details?: Record<string, unknown> }> {
  try {
    await p
  } catch (e) {
    const { name, code, status, details } = e as Error & { code?: string; status?: number; details?: Record<string, unknown> }
    return { name, code, status, details }
  }
  throw new Error('应当失败，却成功了')
}
