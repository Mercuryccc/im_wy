import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createClient, createRuntime } from './index'
import { MockSocket } from './test-socket'
import { loginOkBody } from './test-fetch'

const PENDING = 'im.logout_pending'
const socketFactory = (url: string) => new MockSocket(url) as unknown as WebSocket

/** 假服务端：只有一个会话；refresh 换新令牌、logout 按令牌吊销。mode 模拟断网、没有响应。 */
function fakeServer() {
  const s = {
    mode: 'up' as 'up' | 'down' | 'hang' | 'error',
    calls: [] as string[],
    /** 退出接口收到的令牌。 */
    revoked: [] as Array<string | undefined>,
    /** 浏览器里的 Cookie im_rt（页面读不到）。 */
    cookie: undefined as string | undefined,
    access: undefined as string | undefined,
    n: 0,
    /** 只有退出接口出错。 */
    failLogout: false,
    /** 用这个令牌退出时出错。 */
    failToken: undefined as string | undefined,
    /** 只有刷新接口出错。 */
    failRefresh: false,
    /** 暂停某个接口的响应，返回放行函数。 */
    gate: undefined as Promise<void> | undefined,
  }
  const issue = () => {
    s.n += 1
    s.access = `at_${s.n}`
    s.cookie = `rt_${s.n}`
  }
  const err = (status: number, code: string) => new Response(JSON.stringify({ err: { code, msg: code } }), { status })
  vi.stubGlobal('fetch', async (input: string, init?: RequestInit) => {
    const path = input.replace('/api/v1/auth/', '')
    if (s.mode === 'down') throw new TypeError('Failed to fetch')
    if (s.mode === 'hang') return new Promise((_, reject) => init?.signal?.addEventListener('abort', () => reject(new DOMException('超时', 'AbortError'))))
    s.calls.push(path)
    if (s.mode === 'error') return err(503, 'unavailable')
    const bearer = (init?.headers as Record<string, string>).Authorization?.slice(7)
    if (path === 'login') {
      issue()
      return Response.json(loginOkBody({ access_token: s.access, refresh_token: s.cookie }))
    }
    if (path === 'refresh') {
      if (s.failRefresh) return err(502, 'internal')
      const token = init?.body ? (JSON.parse(String(init.body)) as { refresh_token: string }).refresh_token : s.cookie
      if (!token || token !== s.cookie) return err(401, 'unauthorized')
      issue()
      const body = { access_token: s.access, access_expires_in: 7200, refresh_expires_in: 2592000 }
      await s.gate
      return Response.json(body)
    }
    if (path === 'logout') {
      if (s.failLogout || (bearer && bearer === s.failToken)) return err(503, 'unavailable')
      s.revoked.push(bearer)
      if (bearer === s.access) s.access = undefined
      if (init?.credentials !== 'omit') s.cookie = undefined
      return new Response(null, { status: 204 })
    }
    return Response.json({ id: 9, username: 'IT0021', display_name: '王强', must_change_password: false, roles: [] })
  })
  return s
}

const browser = () => createClient({ clientVersion: '0.1.0', socketFactory })

async function signedIn(client = browser()) {
  await client.login('IT0021', 'Test1234')
  const socket = MockSocket.instances.at(-1)!
  socket.open()
  socket.receive({ t: 'res', id: socket.sent[0]!.id, ok: true, d: {} })
  return client
}

beforeEach(() => {
  MockSocket.instances.length = 0
  localStorage.clear()
  vi.stubGlobal('BroadcastChannel', undefined) // 前面测试留下的客户端不掺进来；几个标签页的情况见 tabs.test.ts
  vi.useFakeTimers()
})
afterEach(() => {
  vi.clearAllTimers()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

describe('退出登录', () => {
  it('联网时：服务端吊销会话，本机不留待办', async () => {
    const server = fakeServer()
    const client = await signedIn()
    const pending: boolean[] = []
    client.onLogoutPending((p) => pending.push(p))
    await client.logout()
    expect(client.state).toBe('anonymous')
    expect(client.user).toBeUndefined()
    expect([server.access, server.cookie]).toEqual([undefined, undefined])
    expect(localStorage.getItem(PENDING)).toBeNull()
    expect(pending).toEqual([])
  })

  it.each(['down', 'hang', 'error'] as const)('服务器连不上（%s）：本机马上退出、断开连接，不报错', async (mode) => {
    const server = fakeServer()
    const client = await signedIn()
    const pending: boolean[] = []
    client.onLogoutPending((p) => pending.push(p))
    server.mode = mode
    const done = client.logout()
    // 不等服务端：状态、用户、连接立即清掉
    expect(client.state).toBe('anonymous')
    expect(client.user).toBeUndefined()
    expect(MockSocket.instances.at(-1)!.readyState).toBe(3)
    await vi.advanceTimersByTimeAsync(5_000)
    await done
    expect(pending).toEqual([true])
    expect(MockSocket.instances).toHaveLength(1)
  })

  it('断网退出后刷新页面：Cookie 还在也不会自动登录回来', async () => {
    const server = fakeServer()
    const client = await signedIn()
    server.mode = 'down'
    await client.logout()
    expect(server.cookie).toBeDefined()

    const reloaded = browser() // 仍然断网
    const pending: boolean[] = []
    reloaded.onLogoutPending((p) => pending.push(p))
    await expect(reloaded.loadSession()).resolves.toBe('anonymous')
    expect(pending).toEqual([true])

    server.mode = 'up' // 恢复联网后再刷新一次：补上吊销，仍停在登录页
    const again = browser()
    await expect(again.loadSession()).resolves.toBe('anonymous')
    expect(again.user).toBeUndefined()
    expect([server.access, server.cookie]).toEqual([undefined, undefined])
    expect(localStorage.getItem(PENDING)).toBeNull()
    expect(MockSocket.instances).toHaveLength(1)
  })

  it('恢复联网后自动补上吊销：每 30 秒试一次，网络恢复事件到了马上试', async () => {
    const server = fakeServer()
    const client = await signedIn()
    const pending: boolean[] = []
    client.onLogoutPending((p) => pending.push(p))
    server.mode = 'down'
    await client.logout()
    await vi.advanceTimersByTimeAsync(65_000)
    expect(server.cookie).toBeDefined()
    server.mode = 'up'
    await vi.advanceTimersByTimeAsync(30_000)
    expect([server.access, server.cookie]).toEqual([undefined, undefined])
    expect(pending).toEqual([true, false])
    expect(client.state).toBe('anonymous')
    const calls = server.calls.length
    await vi.advanceTimersByTimeAsync(120_000)
    expect(server.calls).toHaveLength(calls) // 补上之后不再请求

    await signedIn(client)
    server.mode = 'down'
    await client.logout()
    server.mode = 'up'
    dispatchEvent(new Event('online'))
    await vi.advanceTimersByTimeAsync(0)
    expect(server.cookie).toBeUndefined()
  })

  it('补退出时刷新接口出错：不拿已经换掉的令牌退出了事，记号和提示留着，下次再补', async () => {
    const server = fakeServer()
    const client = await signedIn()
    const pending: boolean[] = []
    client.onLogoutPending((p) => pending.push(p))
    server.failLogout = true // 刷新成功，手里的令牌已经换掉，退出却没成
    await client.logout()
    Object.assign(server, { failLogout: false, failRefresh: true })
    await vi.advanceTimersByTimeAsync(30_000)
    expect([pending, localStorage.getItem(PENDING) !== null, server.cookie !== undefined]).toEqual([[true], true, true])
    server.failRefresh = false
    await vi.advanceTimersByTimeAsync(30_000)
    expect([pending, server.access, server.cookie]).toEqual([[true, false], undefined, undefined])
  })

  it('还没补上就重新登录：先吊销旧会话再登录，新会话不受影响', async () => {
    const server = fakeServer()
    const client = await signedIn()
    server.mode = 'down'
    await client.logout()
    server.mode = 'up'
    server.calls.length = 0
    await signedIn(client)
    expect(server.calls.slice(0, 4)).toEqual(['refresh', 'logout', 'logout', 'login']) // 凭 Cookie 换到的、退出时手里的都吊销
    expect(client.state).toBe('online')
    await vi.advanceTimersByTimeAsync(120_000)
    expect(client.state).toBe('online')
    expect(server.cookie).toBeDefined()
    await expect(browser().loadSession()).resolves.toBe('ok')
  })

  it('刷新接口出错、没补上就换人登录：用手里的令牌吊销前一个人的会话，不带 Cookie，不影响新登录的', async () => {
    const server = fakeServer()
    const client = await signedIn()
    const pending: boolean[] = []
    client.onLogoutPending((p) => pending.push(p))
    server.failRefresh = true
    await client.logout()
    await signedIn(client)
    expect(server.revoked).toEqual(['at_1'])
    expect([pending, server.access, server.cookie]).toEqual([[true, false], 'at_2', 'rt_2'])
  })

  it('换出了令牌、退出接口却一直出错，随后换人登录：换出来的也吊销', async () => {
    const server = fakeServer()
    const client = await signedIn()
    server.failLogout = true
    await client.logout()
    Object.assign(server, { failRefresh: true, failLogout: false })
    await signedIn(client)
    expect(server.revoked).toEqual(['at_2', 'at_1'])
    expect([server.access, server.cookie]).toEqual(['at_3', 'rt_3'])
  })

  it('换出来的没能吊销：退出时手里的照样吊销', async () => {
    const server = fakeServer()
    const client = await signedIn()
    server.failLogout = true
    await client.logout()
    Object.assign(server, { failRefresh: true, failLogout: false, failToken: 'at_2' })
    await signedIn(client)
    await vi.advanceTimersByTimeAsync(1000)
    expect(server.revoked).toEqual(['at_1'])
    expect([server.access, server.cookie]).toEqual(['at_3', 'rt_3'])
  })

  it('还没补上就从统一登录页登录：先吊销再登录，以后打开聊天不会再退出一次', async () => {
    const server = fakeServer()
    const client = await signedIn()
    server.mode = 'down'
    await client.logout()
    server.mode = 'up'
    server.calls.length = 0
    const page = browser() // 统一登录页：刷新过的页面，不恢复聊天
    await page.sso.login('sr_1', 'IT0021', 'Test1234')
    expect(server.calls).toEqual(['refresh', 'logout', '/api/v1/sso/login'])
    await expect(browser().loadSession()).resolves.toBe('anonymous')
    expect(server.calls.filter((c) => c === 'logout')).toHaveLength(1)
  })

  it('从统一登录页登录：没有要补的只发登录，聊天不受影响；没补上的保留记号', async () => {
    const server = fakeServer()
    const client = await signedIn()
    server.calls.length = 0
    await browser().sso.login('sr_1', 'IT0021', 'Test1234')
    expect(server.calls).toEqual(['/api/v1/sso/login'])
    expect(server.cookie).toBeDefined()
    server.mode = 'down'
    await client.logout()
    await expect(browser().sso.login('sr_1', 'IT0021', 'Test1234')).rejects.toThrow()
    expect(localStorage.getItem(PENDING)).not.toBeNull()
    server.failLogout = true
    server.mode = 'up'
    server.calls.length = 0
    await browser().sso.login('sr_1', 'IT0021', 'Test1234')
    expect(server.calls).toEqual(['refresh', 'logout', '/api/v1/sso/login'])
    expect(localStorage.getItem(PENDING)).not.toBeNull()
  })

  it('退出时正好在刷新令牌：晚到的新令牌不会把会话救活，也会被吊销', async () => {
    const server = fakeServer()
    const client = await signedIn()
    let open!: () => void
    server.gate = new Promise((r) => (open = r))
    await vi.advanceTimersByTimeAsync((7200 - 300) * 1000) // 到期前 5 分钟自动刷新
    expect(server.calls.at(-1)).toBe('refresh')
    const done = client.logout()
    server.gate = undefined
    open()
    await vi.advanceTimersByTimeAsync(0)
    await done
    expect(client.state).toBe('anonymous')
    expect(client.user).toBeUndefined()
    expect([server.access, server.cookie]).toEqual([undefined, undefined])
  })

  describe.each([
    ['存储已满，写不进去', ['setItem']],
    ['存储被禁用，读写都报错', ['setItem', 'getItem', 'removeItem']],
  ])('%s', (_, broken) => {
    const breakStorage = () => {
      const real = localStorage
      const call = (name: 'getItem' | 'setItem' | 'removeItem') => (...args: [string, string]) => {
        if (broken.includes(name)) throw new DOMException('存储不可用', 'QuotaExceededError')
        return real[name](...args)
      }
      vi.stubGlobal('localStorage', { getItem: call('getItem'), setItem: call('setItem'), removeItem: call('removeItem') })
    }

    it('联网时照常退出，服务端也吊销', async () => {
      const server = fakeServer()
      const client = await signedIn()
      breakStorage()
      await client.logout()
      expect(client.state).toBe('anonymous')
      expect(client.user).toBeUndefined()
      expect(MockSocket.instances.at(-1)!.readyState).toBe(3)
      expect([server.access, server.cookie]).toEqual([undefined, undefined])
      await vi.advanceTimersByTimeAsync(120_000)
      expect(MockSocket.instances).toHaveLength(1) // 不再重连
    })

    it('断网时也退出，恢复后补上吊销', async () => {
      const server = fakeServer()
      const client = await signedIn()
      const pending: boolean[] = []
      client.onLogoutPending((p) => pending.push(p))
      breakStorage()
      server.mode = 'down'
      await client.logout()
      expect(client.state).toBe('anonymous')
      await expect(client.loadSession()).resolves.toBe('anonymous')
      expect(pending).toEqual([true])
      server.mode = 'up'
      await vi.advanceTimersByTimeAsync(30_000)
      expect([server.access, server.cookie]).toEqual([undefined, undefined])
      expect(pending).toEqual([true, false])
      const calls = server.calls.length
      await vi.advanceTimersByTimeAsync(120_000)
      expect(server.calls).toHaveLength(calls)
    })
  })

  it('同一浏览器的其他标签页也退出，不会用还没吊销的 Cookie 继续', async () => {
    const server = fakeServer()
    const a = await signedIn()
    const b = browser()
    await b.loadSession()
    expect(b.user?.id).toBe(9)
    server.mode = 'down'
    await a.logout()
    dispatchEvent(Object.assign(new Event('storage'), { key: PENDING, newValue: localStorage.getItem(PENDING) }))
    expect(b.state).toBe('anonymous')
    expect(b.user).toBeUndefined()
  })

  it('桌面端断网退出：删掉保存的刷新令牌，设备 ID 保留；恢复后补上吊销', async () => {
    const server = fakeServer()
    const data = new Map<string, unknown>()
    const store = { get: async (k: string) => data.get(k), set: async (k: string, v: unknown) => void (v === undefined ? data.delete(k) : data.set(k, v)) }
    const runtime = { ...createRuntime(), kind: 'tauri' as const, store }
    const client = await signedIn(createClient({ clientVersion: '0.1.0', socketFactory, runtime }))
    expect(data.has('im.refresh')).toBe(true)
    server.mode = 'down'
    await client.logout()
    expect(client.state).toBe('anonymous')
    expect([...data.keys()]).toEqual(['im.device_id', 'im.devices'])
    await expect(createClient({ clientVersion: '0.1.0', socketFactory, runtime }).loadSession()).resolves.toBe('anonymous')
    server.mode = 'up'
    await vi.advanceTimersByTimeAsync(30_000)
    expect(server.access).toBeUndefined()
  })
})
