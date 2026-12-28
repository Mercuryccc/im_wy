import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createClient, createRuntime, detectRuntime } from './index'
import { MockSocket } from './test-socket'
import { mockFetch, loginOkBody } from './test-fetch'

const mockSocketFactory = (url: string) => new MockSocket(url) as unknown as WebSocket

beforeEach(() => {
  MockSocket.instances.length = 0
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('运行时检测', () => {
  it('jsdom 下检测为浏览器端', () => {
    expect(detectRuntime()).toBe('browser')
    expect(createRuntime().kind).toBe('browser')
  })
})

describe('登录与连接', () => {
  it('登录成功后建立 WebSocket，auth 是第一帧，res 到达后转 online', async () => {
    vi.stubGlobal('fetch', mockFetch({ '/api/v1/auth/login': loginOkBody() }))
    const client = createClient({ clientVersion: '0.1.0', socketFactory: mockSocketFactory })
    const states: string[] = []
    client.onStateChange((s) => states.push(s))
    await expect(client.login('IT0021', 'Test1234')).resolves.toBe('ok')
    expect(client.user?.username).toBe('IT0021')

    const socket = MockSocket.instances.at(-1)!
    expect(socket).toBeDefined()
    socket.open() // 传输层等 socket 握手完成后才发 auth
    // auth 是第一帧，带令牌、设备 ID 与客户端版本
    const authFrame = socket.sent[0]!
    const auth = authFrame.d as { token: string; client_version: string; device_id?: string }
    expect(authFrame.t).toBe('auth')
    expect(auth.token).toMatch(/^at_/)
    expect(auth.client_version).toBe('0.1.0')
    // 服务端回 res → online，并记下服务端时间用于校正本机时钟
    const localNow = Date.now()
    socket.receive({ t: 'res', id: authFrame.id, ok: true, d: { ping_interval: 25, server_time: new Date(localNow - 60_000).toISOString() } })
    expect(client.state).toBe('online')
    expect(states).toContain('online')
    expect(Math.abs(client.serverNow() - (localNow - 60_000))).toBeLessThan(2000)
  })

  it('撤回时限：先按 2 分钟；登录、后台改了、撤回被拒时换成服务端给的，没给就沿用', async () => {
    vi.stubGlobal('fetch', mockFetch({ '/api/v1/auth/login': loginOkBody() }))
    const client = createClient({ clientVersion: '0.1.0', socketFactory: mockSocketFactory })
    const seen: number[] = []
    client.onRecallWindow((ms) => seen.push(ms / 1000))
    await client.login('IT0021', 'Test1234')
    const socket = MockSocket.instances.at(-1)!
    socket.open()
    socket.receive({ t: 'res', id: socket.sent[0]!.id, ok: true, d: { recall_window: 300 } })
    socket.receive({ t: 'event.push', d: { kind: 'msg_settings', recall_window: 600 } })
    socket.receive({ t: 'event.push', d: { kind: 'msg_settings' } })
    const refused = client.wsRequest('msg.recall', { conv_id: 1, msg_id: 'm1' })
    socket.receive({ t: 'res', id: socket.sent.at(-1)!.id, ok: false, err: { code: 'recall_expired', msg: '已超过 1 分钟，不能撤回', details: { limit_seconds: 60 } } })
    await expect(refused).rejects.toMatchObject({ code: 'recall_expired', message: '已超过 1 分钟，不能撤回' })
    expect(seen).toEqual([120, 300, 600, 60])
    client.onRecallWindow((ms) => seen.push(ms / 1000)) // 后登记的也马上拿到现在的
    expect(seen.at(-1)).toBe(60)
  })

  it('桌面端配置了服务器地址：接口和长连接都连它，不带 Cookie', async () => {
    const urls: string[] = []
    const credentials: unknown[] = []
    const ws: string[] = []
    const client = createClient({
      clientVersion: '0.1.0',
      serverUrl: 'https://im.local:8443/',
      fetcher: async (input, init) => {
        urls.push(String(input))
        credentials.push(init?.credentials)
        return Response.json(String(input).endsWith('/login') ? loginOkBody() : { items: [] })
      },
      socketFactory: (url) => {
        ws.push(url)
        return mockSocketFactory(url)
      },
    })
    await client.login('IT0021', 'Test1234')
    await client.convs.members(1)
    expect(urls[0]).toBe('https://im.local:8443/api/v1/auth/login')
    expect(urls.at(-1)).toBe('https://im.local:8443/api/v1/convs/1/members')
    expect(new Set(credentials)).toEqual(new Set(['omit']))
    expect(ws).toEqual(['wss://im.local:8443/ws'])
    expect(client.rest.resolveUrl('/readyz')).toBe('https://im.local:8443/readyz')
  })

  it('密码错误抛 ApiError 并带剩余次数', async () => {
    vi.stubGlobal('fetch', mockFetch({
      '/api/v1/auth/login': { status: 401, body: { err: { code: 'wrong_password', msg: '密码错误，还可尝试 2 次', details: { remaining_attempts: 2 } } } },
    }))
    const client = createClient({ clientVersion: '0.1.0' })
    await expect(client.login('IT0021', 'bad')).rejects.toMatchObject({
      code: 'wrong_password',
      details: { remaining_attempts: 2 },
    })
  })

  it('登录后从 /auth/me 填充后台角色（决定是否显示“管理后台”入口）', async () => {
    vi.stubGlobal('fetch', vi.fn(async (input: string) => {
      const path = new URL(input, 'http://x').pathname
      if (path === '/api/v1/auth/login') return Response.json(loginOkBody())
      if (path === '/api/v1/auth/me') return Response.json({ id: 9, username: 'IT0021', display_name: '王强', must_change_password: false, roles: [{ role: 'sysadmin' }] })
      throw new Error('unexpected ' + path)
    }))
    const client = createClient({ clientVersion: '0.1.0', socketFactory: mockSocketFactory })
    await client.login('IT0021', 'Test1234')
    await vi.waitFor(() => expect(client.roles).toEqual([{ role: 'sysadmin' }]))
  })

  it('must_change_password 时不建连接，改密后才连接', async () => {
    vi.stubGlobal('fetch', mockFetch({
      '/api/v1/auth/login': loginOkBody({ must_change_password: true }),
      '/api/v1/auth/password': {},
      '/api/v1/auth/refresh': { access_token: 'at_2', access_expires_in: 7200, refresh_expires_in: 2592000 },
    }))
    const client = createClient({ clientVersion: '0.1.0', socketFactory: mockSocketFactory })
    await expect(client.login('IT0031', 'Test1234')).resolves.toBe('must-change-password')
    expect(client.state).toBe('must-change-password')
    expect(MockSocket.instances.length).toBe(0)
    await client.changePassword('Test1234', 'NewPass123')
    expect(MockSocket.instances.length).toBe(1)
  })

  it('没改密就刷新页面：仍然要先改密，不建连接；改密后才连接', async () => {
    vi.stubGlobal('fetch', mockFetch({
      '/api/v1/auth/refresh': loginOkBody(),
      '/api/v1/auth/me': { id: 31, username: 'IT0031', display_name: '新同事', must_change_password: true, roles: [] },
      '/api/v1/auth/password': {},
    }))
    const client = createClient({ clientVersion: '0.1.0', socketFactory: mockSocketFactory })
    await expect(client.loadSession()).resolves.toBe('must-change-password')
    await expect(client.loadSession()).resolves.toBe('must-change-password')
    expect([client.state, client.user?.username, MockSocket.instances.length]).toEqual(['must-change-password', 'IT0031', 0])
    await client.changePassword('Test1234', 'NewPass123')
    expect([client.state, MockSocket.instances.length]).toEqual(['connecting', 1])
  })

  it('loadSession 凭 Cookie 刷新恢复会话（浏览器端不传请求体）', async () => {
    const calls: Array<{ path: string; body?: string; credentials?: string }> = []
    vi.stubGlobal('fetch', vi.fn(async (input: string, init?: RequestInit) => {
      const path = new URL(input, 'http://x').pathname
      calls.push({ path, body: init?.body as string, credentials: init?.credentials })
      if (path === '/api/v1/auth/refresh') {
        return Response.json(loginOkBody())
      }
      if (path === '/api/v1/auth/me')
        return Response.json({ id: 9, username: 'IT0021', display_name: '王强', must_change_password: false, roles: [] })
      throw new Error('unexpected ' + path)
    }))
    const client = createClient({ clientVersion: '0.1.0', socketFactory: mockSocketFactory })
    await expect(client.loadSession()).resolves.toBe('ok')
    const refresh = calls.find((c) => c.path === '/api/v1/auth/refresh')
    expect(refresh?.body).toBeUndefined()
    expect(refresh?.credentials).toBe('include')
    expect(client.user?.username).toBe('IT0021')
  })

  it('kicked 推送后清空会话并停止重连', async () => {
    vi.stubGlobal('fetch', mockFetch({ '/api/v1/auth/login': loginOkBody() }))
    const client = createClient({ clientVersion: '0.1.0', socketFactory: mockSocketFactory })
    await client.login('IT0021', 'Test1234')
    const socket = MockSocket.instances.at(-1)!
    socket.open()
    socket.receive({ t: 'res', id: socket.sent[0]!.id, ok: true, d: {} })
    const kicked: string[] = []
    client.onKicked((info) => kicked.push(info.code))
    socket.receive({ t: 'event.push', d: { kind: 'kicked', reason: 'same_platform_login', msg: '你的账号在另一台 Windows 电脑上登录' } })
    expect(kicked).toEqual(['same_platform_login'])
    expect(client.state).toBe('anonymous')
    const count = MockSocket.instances.length
    socket.close(4003)
    await new Promise((r) => setTimeout(r, 2100))
    expect(MockSocket.instances.length).toBe(count) // 不重连
  })

  it('auth 成功后撤掉超时：连接不会在 10 秒后被自己关掉重连', async () => {
    vi.useFakeTimers()
    try {
      vi.stubGlobal('fetch', mockFetch({ '/api/v1/auth/login': loginOkBody() }))
      const client = createClient({ clientVersion: '0.1.0', socketFactory: mockSocketFactory })
      const states: string[] = []
      client.onStateChange((s) => states.push(s))
      await client.login('IT0021', 'Test1234')
      const socket = MockSocket.instances.at(-1)!
      socket.open()
      socket.receive({ t: 'res', id: socket.sent[0]!.id, ok: true, d: { ping_interval: 25 } })
      await vi.advanceTimersByTimeAsync(35_000)
      expect(client.state).toBe('online')
      expect(states).not.toContain('reconnecting')
      expect(socket.readyState).toBe(1)
      expect(MockSocket.instances.length).toBe(1)
      // 期间只发过 auth 和一次心跳
      expect(socket.sent.map((f) => f.t)).toEqual(['auth', 'ping'])
    } finally {
      vi.useRealTimers()
    }
  })

  it('auth 一直不回 res：10 秒后以 4001 关闭并重连', async () => {
    vi.useFakeTimers()
    try {
      vi.stubGlobal('fetch', mockFetch({
        '/api/v1/auth/login': loginOkBody(),
        '/api/v1/auth/refresh': { access_token: 'at_2', access_expires_in: 7200, refresh_expires_in: 2592000 },
      }))
      const client = createClient({ clientVersion: '0.1.0', socketFactory: mockSocketFactory })
      await client.login('IT0021', 'Test1234')
      const socket = MockSocket.instances.at(-1)!
      let closedWith: number | undefined
      const realClose = socket.close.bind(socket)
      socket.close = (code) => {
        closedWith = code
        realClose(code)
      }
      socket.open()
      await vi.advanceTimersByTimeAsync(10_000)
      expect(closedWith).toBe(4001)
      expect(MockSocket.instances.length).toBe(2)
    } finally {
      vi.useRealTimers()
    }
  })

  it('页面刷新后 loadSession 恢复会话：auth 帧带上登录时存下的设备 ID', async () => {
    localStorage.clear()
    localStorage.setItem('im.device_id', 'dv_saved')
    vi.stubGlobal('fetch', mockFetch({
      '/api/v1/auth/refresh': { access_token: 'at_2', access_expires_in: 7200, refresh_expires_in: 2592000 },
      '/api/v1/auth/me': { id: 9, username: 'IT0021', display_name: '王强', must_change_password: false, roles: [] },
    }))
    const client = createClient({ clientVersion: '0.1.0', socketFactory: mockSocketFactory })
    await expect(client.loadSession()).resolves.toBe('ok')
    const socket = MockSocket.instances.at(-1)!
    socket.open()
    expect(socket.sent[0]).toMatchObject({ t: 'auth', d: { token: 'at_2', device_id: 'dv_saved' } })
  })

  it('auth 被拒（4001）：刷新令牌后立即重连；连续被拒改按间隔重连，不空转', async () => {
    vi.useFakeTimers()
    try {
      let refreshes = 0
      vi.stubGlobal('fetch', vi.fn(async (input: string) => {
        const path = new URL(input, 'http://x').pathname
        if (path === '/api/v1/auth/login') return Response.json(loginOkBody())
        if (path === '/api/v1/auth/me') return Response.json({ id: 9, username: 'IT0021', display_name: '王强', must_change_password: false, roles: [] })
        if (path === '/api/v1/auth/refresh') {
          refreshes += 1
          return Response.json({ access_token: `at_r${refreshes}`, access_expires_in: 7200, refresh_expires_in: 2592000 })
        }
        throw new Error('unexpected ' + path)
      }))
      const client = createClient({ clientVersion: '0.1.0', socketFactory: mockSocketFactory, random: () => 0 })
      await client.login('IT0021', 'Test1234')
      const tokens: unknown[] = []
      const reject = async () => {
        const socket = MockSocket.instances.at(-1)!
        socket.open()
        tokens.push((socket.sent[0]!.d as { token: string }).token)
        socket.receive({ t: 'res', id: socket.sent[0]!.id, ok: false, err: { code: 'unauthorized', msg: '登录已失效，请重新登录' } })
        socket.close(4001)
        await vi.advanceTimersByTimeAsync(0)
      }
      await reject()
      // 第一次被拒：刷新令牌，带新令牌立即重连
      expect(refreshes).toBe(1)
      expect(MockSocket.instances.length).toBe(2)
      await reject()
      expect(tokens).toEqual(['at_test', 'at_r1'])
      // 紧接着又被拒：不立即重连，按间隔（1 秒起）再连
      expect(refreshes).toBe(2)
      expect(MockSocket.instances.length).toBe(2)
      await vi.advanceTimersByTimeAsync(1000)
      expect(MockSocket.instances.length).toBe(3)
      // 连上后计数清零：之后再被拒又是立即重连
      const ok = MockSocket.instances.at(-1)!
      ok.open()
      ok.receive({ t: 'res', id: ok.sent[0]!.id, ok: true, d: {} })
      expect(client.state).toBe('online')
      ok.close(4001)
      await vi.advanceTimersByTimeAsync(0)
      expect(MockSocket.instances.length).toBe(4)
    } finally {
      vi.useRealTimers()
    }
  })
})
