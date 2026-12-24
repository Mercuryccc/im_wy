import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createClient, type ImClient } from './index'
import { MockSocket } from './test-socket'

/** 同一浏览器：各标签页共用一个会话（一个 Cookie，只有最近换到的访问令牌有效）、一把锁、一条广播通道。 */
function browser(delay: () => number = () => 0) {
  const s = {
    token: '', n: 0, user: 9, name: '', refreshes: 0, calls: [] as string[], made: 0, device: '', devices: [] as string[],
    refresh: 'ok' as 'ok' | 'rejected' | 'busy', me: 'ok' as 'ok' | 'down', down: false,
    /** 每个设备是谁的；每个人没有吊销的访问令牌。 */
    owner: {} as Record<string, number>, live: new Map<number, string>(), sent: [] as Array<string | undefined>,
  }
  const wait = () => new Promise((r) => setTimeout(r, delay()))
  const issue = () => {
    s.live.set(s.user, (s.token = `at_${(s.n += 1)}`))
    return { access_token: s.token, access_expires_in: 7200, refresh_expires_in: 2592000 }
  }
  const denied = () => Response.json({ err: { code: 'unauthorized', msg: '登录已失效，请重新登录' } }, { status: 401 })
  const answer = (path: string, init?: RequestInit): Response => {
    if (path === '/auth/login') {
      const body = JSON.parse(String(init?.body)) as { username: string; device: { id?: string } }
      s.user = body.username === 'IT0002' ? 21 : 9
      s.name = body.username
      s.sent.push(body.device.id)
      // 不认识这个设备 ID（没有、是别人的、已被移除）就发一个新的
      if (body.device.id && s.devices.includes(body.device.id) && s.owner[body.device.id] === s.user) s.device = body.device.id
      else s.devices.push((s.device = `dv_${(s.made += 1)}`))
      s.owner[s.device] = s.user
      return Response.json({ ...issue(), device_id: s.device, must_change_password: false, user: { id: s.user, username: s.name, display_name: 'x' } })
    }
    if (path === '/auth/refresh') {
      s.refreshes += 1
      if (s.refresh === 'busy') return Response.json({ err: { code: 'rate_limited', msg: '请求太多' } }, { status: 429 })
      return s.refresh === 'ok' ? Response.json(issue()) : denied()
    }
    if (path === '/auth/logout') {
      for (const [id, token] of s.live) if ((init?.headers as Record<string, string>).Authorization === `Bearer ${token}`) s.live.delete(id)
      if (init?.credentials !== 'omit') s.refresh = 'rejected' // 不管令牌是谁的，都清掉 Cookie
      return new Response(null, { status: 204 })
    }
    if (path === '/auth/me' && s.me === 'down') throw new TypeError('断网')
    if ((init?.headers as Record<string, string>).Authorization !== `Bearer ${s.token}`) return denied()
    return Response.json(path === '/auth/me' ? { id: s.user, username: s.name, display_name: 'x', must_change_password: false, roles: [] } : { path })
  }
  const fetcher = async (input: string, init?: RequestInit) => {
    const path = input.replace('/api/v1', '')
    await wait()
    s.calls.push(path)
    if (s.down) throw new TypeError('断网')
    const res = answer(path, init)
    await wait()
    return res
  }
  const tab = (realtime: boolean): ImClient =>
    createClient({ clientVersion: '0.1.0', realtime, fetcher, socketFactory: (url) => new MockSocket(url) as unknown as WebSocket })
  return { s, tab }
}

/** 假的广播通道：晚一点送到，不发给自己。 */
class FakeChannel {
  static all: FakeChannel[] = []
  static lag = 1
  onmessage?: (e: { data: unknown }) => void
  constructor() {
    FakeChannel.all.push(this)
  }
  postMessage(data: unknown): void {
    for (const c of FakeChannel.all) if (c !== this) setTimeout(() => c.onmessage?.({ data }), FakeChannel.lag)
  }
}

function locks() {
  let tail: Promise<unknown> = Promise.resolve()
  let held = 0
  const run = async (fn: (lock: unknown) => Promise<unknown>) => {
    try {
      return await fn({})
    } finally {
      held -= 1
    }
  }
  return {
    request: (_: string, a: unknown, b?: (lock: unknown) => Promise<unknown>) => {
      const fn = b ?? (a as (lock: unknown) => Promise<unknown>)
      if (b && held) return fn(null)
      held += 1
      return (tail = tail.then(
        () => run(fn),
        () => run(fn),
      ))
    },
  }
}

beforeEach(() => {
  localStorage.clear()
  MockSocket.instances.length = 0
  FakeChannel.all = []
  FakeChannel.lag = 1
  vi.stubGlobal('BroadcastChannel', FakeChannel)
  vi.stubGlobal('navigator', { locks: locks() })
})
afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

const settle = () => new Promise((r) => setTimeout(r, 20))

describe('同一浏览器的几个标签页', () => {
  it('打开后台不影响聊天页：新令牌发给聊天页，它的请求不用先失败一次', async () => {
    const { s, tab } = browser()
    const chat = tab(true)
    await chat.login('IT0021', 'x')
    const admin = tab(false)
    await admin.loadSession()
    await settle()
    s.calls.length = 0
    await expect(chat.rest.get('/history')).resolves.toEqual({ path: '/history' })
    await expect(admin.rest.get('/users')).resolves.toEqual({ path: '/users' })
    expect(s.calls).toEqual(['/history', '/users'])
    // 令牌不写进存储
    expect(JSON.stringify({ ...localStorage })).not.toContain('at_')
  })

  it('广播没收到时，聊天页收到 401 也会自己换令牌再重试', async () => {
    vi.stubGlobal('BroadcastChannel', undefined)
    const { tab } = browser()
    const chat = tab(true)
    await chat.login('IT0021', 'x')
    await tab(false).loadSession()
    await expect(chat.rest.get('/history')).resolves.toEqual({ path: '/history' })
    expect(chat.user?.id).toBe(9)
  })

  it('几页的定时刷新同时到期：只换一次，都拿到新令牌并重新计时', async () => {
    const { s, tab } = browser()
    vi.useFakeTimers()
    const chat = tab(true)
    const login = chat.login('IT0021', 'x')
    await vi.advanceTimersByTimeAsync(10)
    await login
    const admin = tab(false)
    const load = admin.loadSession()
    await vi.advanceTimersByTimeAsync(10)
    await load
    for (let round = 2; round < 5; round += 1) {
      await vi.advanceTimersByTimeAsync(6900_000)
      await vi.advanceTimersByTimeAsync(100)
      expect(s.refreshes).toBe(round)
    }
  })

  it('几页的令牌都失效、同时发请求：都成功，谁也不退出；广播晚到也一样', async () => {
    vi.useFakeTimers() // 虚拟时间加固定的随机数：先后每次都一样，机器再慢也不影响
    let seed = 0
    vi.spyOn(Math, 'random').mockImplementation(() => (seed = (seed * 48271) % 2147483647) / 2147483647)
    const run = async <T>(p: Promise<T>) => {
      let done = false
      void p.finally(() => (done = true)).catch(() => {})
      while (!done) await vi.advanceTimersByTimeAsync(1)
      return p
    }
    // 最后一组：前一页刚换到的令牌，接连被没等到广播的两页作废，只重试两次不够
    for (const [slow, lag] of [[6, 0], [6, 1], [6, 30], [20, 100]] as const) {
      for (const lock of [true, false]) {
        seed = 23757
        FakeChannel.all = []
        FakeChannel.lag = lag
        vi.stubGlobal('navigator', lock ? { locks: locks() } : {})
        const { s, tab } = browser(() => Math.random() * slow)
        const pages = [tab(false), tab(false), tab(true)]
        await run(pages[0]!.login('IT0021', 'x'))
        await run(pages[1]!.loadSession())
        await run(pages[2]!.loadSession())
        const expired = vi.fn()
        for (const p of pages) p.onSessionExpired(expired)
        for (let round = 0; round < 5; round += 1) {
          s.token = '别的'
          const got = await run(Promise.allSettled(pages.map((p, i) => p.rest.post(`/p${i}`))))
          if (lock) expect(got.map((r) => r.status), `${lag}`).toEqual(['fulfilled', 'fulfilled', 'fulfilled'])
        }
        expect([expired.mock.calls.length, pages.map((p) => p.user?.id)]).toEqual([0, [9, 9, 9]])
      }
    }
  })

  it('换了人登录：不接那个人的令牌；自己的请求失败后查出来，回登录页', async () => {
    const { s, tab } = browser()
    const [chat, admin] = [tab(true), tab(false)]
    await admin.login('IT0021', 'x')
    await chat.login('IT0002', 'x')
    await settle()
    s.calls.length = 0
    await expect(admin.rest.post('/disable')).rejects.toMatchObject({ status: 401 })
    expect(s.calls.filter((c) => c === '/disable')).toHaveLength(1)
    expect([admin.state, admin.user]).toEqual(['anonymous', undefined])
  })

  it('两页都留着别人的设备 ID、先后登录同一账号：是同一个终端；设备 ID 换了以后聊天页还能重连', async () => {
    const { s, tab } = browser()
    localStorage.setItem('im.device_id', 'dv_别人的')
    const [chat, admin] = [tab(true), tab(false)]
    s.refresh = 'rejected'
    for (const p of [chat, admin]) await expect(p.loadSession()).resolves.toBe('anonymous')
    s.refresh = 'ok'
    await chat.login('IT0021', 'x')
    await admin.login('IT0021', 'x')
    await settle()
    expect([chat.deviceId, admin.deviceId, s.devices]).toEqual(['dv_1', 'dv_1', ['dv_1']])
    /** 断线重连，返回 auth 帧里的令牌和设备 ID：要和服务端现在的会话一致，不然一直被拒。 */
    const reconnect = () => {
      MockSocket.instances.at(-1)!.close(1006)
      chat.retryNow()
      const socket = MockSocket.instances.at(-1)!
      socket.open()
      const { id, d } = socket.sent[0] as { id: number; d: { token: string; device_id: string } }
      socket.receive({ t: 'res', id, ok: true, d: {} })
      return [d.token === s.token, d.device_id, chat.state]
    }
    expect(reconnect()).toEqual([true, 'dv_1', 'online'])
    // 这个终端被移除，在后台重新登录得到新的设备 ID
    s.devices = []
    await admin.logout()
    s.refresh = 'ok'
    await admin.login('IT0021', 'x')
    await settle()
    expect(reconnect()).toEqual([true, 'dv_2', 'online'])
  })

  it.each(['退出登录', '令牌过期'])('在后台换了另一个账号，聊天页%s后再登录：沿用本人原来的设备 ID', async (how) => {
    const { s, tab } = browser()
    const [chat, admin] = [tab(true), tab(false)]
    await chat.login('IT0021', 'x')
    await admin.login('IT0002', 'x')
    await settle()
    expect([chat.deviceId, admin.deviceId]).toEqual(['dv_1', 'dv_2'])
    if (how === '退出登录') await chat.logout()
    else await chat.rest.get('/history').catch(() => {})
    expect(chat.state).toBe('anonymous')
    s.refresh = 'ok'
    await chat.login('it0021 ', 'x')
    expect([s.sent.at(-1), chat.deviceId, s.devices]).toEqual(['dv_1', 'dv_1', ['dv_1', 'dv_2']])
    // 重新打开的页面也一样；后台那个账号仍用它自己的
    await tab(false).login('IT0002', 'x')
    await tab(true).login('IT0021', 'x')
    expect([s.sent.slice(-2), s.devices.length]).toEqual([['dv_2', 'dv_1'], 2])
  })

  it('在后台换了另一个账号，在聊天页退出：两个人的会话都吊销；断网时退出的，恢复后都补上', async () => {
    vi.useFakeTimers()
    const { s, tab } = browser()
    const run = async (p: Promise<unknown>) => (await vi.advanceTimersByTimeAsync(100), p)
    for (const down of [false, true]) {
      const [chat, admin] = [tab(true), tab(false)]
      s.refresh = 'ok'
      await run(chat.login('IT0021', 'x'))
      await run(admin.login('IT0002', 'x'))
      expect(s.live.size).toBe(2)
      s.down = down
      await run(chat.logout())
      expect(s.live.size).toBe(down ? 2 : 0)
      s.down = false
      await vi.advanceTimersByTimeAsync(30_000)
      expect(s.live.size).toBe(0)
    }
  })

  it('在后台换了另一个账号，在聊天页退出时刷新接口返回一次 429：恢复后两个人的会话都吊销', async () => {
    vi.useFakeTimers()
    const { s, tab } = browser()
    const run = async (p: Promise<unknown>) => (await vi.advanceTimersByTimeAsync(100), p)
    const [chat, admin] = [tab(true), tab(false)]
    await run(chat.login('IT0021', 'x'))
    await run(admin.login('IT0002', 'x'))
    s.refresh = 'busy'
    await run(chat.logout())
    s.refresh = 'ok'
    await vi.advanceTimersByTimeAsync(31_000)
    expect(s.live.size).toBe(0)
  })

  it.each(['刷新后台页', '在后台重新登录'])('在后台换了另一个账号，断网时从聊天页退出，恢复后先%s：聊天页随后仍吊销本人的，提示那时才消失', async (how) => {
    vi.useFakeTimers()
    const { s, tab } = browser()
    const run = async (p: Promise<unknown>) => (await vi.advanceTimersByTimeAsync(100), p)
    const [chat, admin] = [tab(true), tab(false)]
    await run(chat.login('IT0021', 'x'))
    await run(admin.login('IT0002', 'x'))
    const pending: boolean[] = []
    chat.onLogoutPending((p) => pending.push(p))
    s.down = true
    await run(chat.logout())
    s.down = false
    await run(how === '刷新后台页' ? tab(false).loadSession() : tab(false).login('IT0002', 'x'))
    expect([s.live.has(9), pending]).toEqual([true, [true]])
    const cookie = s.refresh
    await vi.advanceTimersByTimeAsync(31_000)
    expect([[...s.live.keys()], pending, s.refresh]).toEqual([how === '刷新后台页' ? [] : [21], [true, false], cookie])
  })

  it('在后台换了另一个账号，从后台退出：聊天页跟着退出，本人的会话也吊销，不动 Cookie', async () => {
    const { s, tab } = browser()
    const [chat, admin] = [tab(true), tab(false)]
    await chat.login('IT0021', 'x')
    await admin.login('IT0002', 'x')
    await admin.logout()
    expect([...s.live.keys()]).toEqual([9])
    s.refresh = 'ok' // 后台又登录了，聊天页的退出才到
    dispatchEvent(Object.assign(new Event('storage'), { key: 'im.logout_pending', newValue: '1' }))
    expect(chat.state).toBe('anonymous')
    await settle()
    expect([s.live.size, s.refresh]).toEqual([0, 'ok'])
  })

  it('登录期间改了工号，又在后台换过账号：用新工号登录仍沿用原来的设备 ID', async () => {
    const { s, tab } = browser()
    const [chat, admin] = [tab(true), tab(false)]
    await chat.login('IT0021', 'x')
    s.name = 'IT0099'
    s.token = 'at_other' // 让下一次请求去换令牌
    await chat.rest.get('/history')
    await admin.login('IT0002', 'x')
    await settle()
    await chat.rest.get('/history').catch(() => {})
    expect(chat.state).toBe('anonymous')
    await chat.login('IT0099', 'x')
    expect([s.sent.at(-1), s.devices]).toEqual(['dv_1', ['dv_1', 'dv_2']])
    // 存储写不进去时照常换令牌
    const real = localStorage
    vi.stubGlobal('localStorage', { getItem: (k: string) => real.getItem(k), removeItem: (k: string) => real.removeItem(k), setItem: () => { throw new DOMException('满了', 'QuotaExceededError') } })
    s.token = 'at_other'
    await expect(chat.rest.get('/history')).resolves.toEqual({ path: '/history' })
    vi.stubGlobal('localStorage', real)
  })

  it('打开页面时没问到服务器：和没有登录分开说，恢复后再试能进', async () => {
    const { s, tab } = browser()
    await tab(false).login('IT0021', 'x')
    const page = tab(false)
    s.refresh = 'busy'
    await expect(page.loadSession()).resolves.toBe('unreachable')
    s.refresh = 'ok'
    s.me = 'down'
    await expect(page.loadSession()).resolves.toBe('unreachable')
    s.me = 'ok'
    await expect(page.loadSession()).resolves.toBe('ok')
    s.refresh = 'rejected'
    await expect(tab(false).loadSession()).resolves.toBe('anonymous')
  })

  it('换到令牌但查不出是谁的：不换上，保留会话，下次请求再试', async () => {
    const { s, tab } = browser()
    const admin = tab(false)
    await admin.login('IT0021', 'x')
    await settle()
    s.token = '别的'
    s.me = 'down'
    await expect(admin.rest.get('/a')).rejects.toMatchObject({ status: 401 })
    expect(admin.state).toBe('online')
    s.me = 'ok'
    await expect(admin.rest.get('/a')).resolves.toEqual({ path: '/a' })
  })

  it('晚到的旧令牌不接', async () => {
    const { tab } = browser()
    const [a, b] = [tab(false), tab(false)]
    await a.login('IT0021', 'x')
    await b.loadSession()
    const late = FakeChannel.all[0]!
    late.onmessage?.({ data: { user_id: 9, access_token: 'old', access_expires_in: 7200, at: Date.now() - 60_000 } })
    await settle()
    await expect(a.rest.get('/a')).resolves.toEqual({ path: '/a' })
  })
})
