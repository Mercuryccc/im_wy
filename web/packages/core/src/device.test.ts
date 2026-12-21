import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createClient, createRuntime, type Store } from './index'
import { MockSocket } from './test-socket'
import { loginOkBody, mockFetch } from './test-fetch'

const socketFactory = (url: string) => new MockSocket(url) as unknown as WebSocket

beforeEach(() => {
  MockSocket.instances.length = 0
  localStorage.clear()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

function memoryStore(): Store & { data: Map<string, unknown> } {
  const data = new Map<string, unknown>()
  return {
    data,
    get: async (k) => data.get(k),
    set: async (k, v) => void (v === undefined ? data.delete(k) : data.set(k, v)),
  }
}

/** 桌面端：runtime.store 换成可检查的内存实现（应用里是 DPAPI 的秘密存储）。 */
function desktopClient(extra: { onWipe?: () => Promise<void> } = {}) {
  const store = memoryStore()
  const client = createClient({ clientVersion: '0.1.0', socketFactory, runtime: { ...createRuntime(), kind: 'tauri', store }, ...extra })
  return { client, store }
}

async function online(client: ReturnType<typeof createClient>) {
  await client.login('IT0021', 'Test1234')
  const socket = MockSocket.instances.at(-1)!
  socket.open()
  socket.receive({ t: 'res', id: socket.sent[0]!.id, ok: true, d: {} })
  return socket
}

describe('远程擦除', () => {
  it('在线收到 device_wipe：删本地数据和设备 ID，回登录页并提示，不重连', async () => {
    vi.stubGlobal('fetch', mockFetch({ '/api/v1/auth/login': loginOkBody() }))
    const onWipe = vi.fn(async () => {})
    const { client, store } = desktopClient({ onWipe })
    const socket = await online(client)
    expect(store.data.get('im.device_id')).toBe('dv_test')
    const wiped: string[] = []
    client.onWiped((msg) => wiped.push(msg))
    socket.receive({ t: 'event.push', d: { kind: 'device_wipe', device_id: 'dv_test', msg: '管理员已清除本机的聊天数据，请重新登录' } })
    await vi.waitFor(() => expect(wiped).toEqual(['管理员已清除本机的聊天数据，请重新登录']))
    expect(onWipe).toHaveBeenCalledTimes(1)
    expect(client.state).toBe('anonymous')
    expect(store.data.size).toBe(0) // 设备 ID 和刷新令牌都没了
    const count = MockSocket.instances.length
    socket.close(4003)
    await new Promise((r) => setTimeout(r, 1100))
    expect(MockSocket.instances.length).toBe(count)
  })

  it('auth 回 device_wiped（离线时被擦除）：同样擦除；浏览器端删 localStorage 里的设备 ID', async () => {
    vi.stubGlobal('fetch', mockFetch({ '/api/v1/auth/login': loginOkBody() }))
    const client = createClient({ clientVersion: '0.1.0', socketFactory })
    await client.login('IT0021', 'Test1234')
    expect(localStorage.getItem('im.device_id')).toBe('dv_test')
    const wiped: string[] = []
    client.onWiped((msg) => wiped.push(msg))
    const socket = MockSocket.instances.at(-1)!
    socket.open()
    socket.receive({ t: 'res', id: socket.sent[0]!.id, ok: false, err: { code: 'device_wiped', msg: '', details: { device_id: 'dv_test' } } })
    await vi.waitFor(() => expect(wiped).toEqual(['本设备的数据已被管理员清除，请重新登录']))
    expect(localStorage.getItem('im.device_id')).toBeNull()
    expect(client.state).toBe('anonymous')
  })

  it('刷新回 403 device_wiped：擦除后回登录页', async () => {
    vi.stubGlobal('fetch', mockFetch({
      '/api/v1/auth/refresh': { status: 403, body: { err: { code: 'device_wiped', msg: '本设备的数据已被管理员清除，请重新登录', details: { device_id: 'dv_1' } } } },
    }))
    const onWipe = vi.fn(async () => {})
    const { client, store } = desktopClient({ onWipe })
    store.data.set('im.device_id', 'dv_1')
    store.data.set('im.refresh', { refresh_token: 'rt_1', device_id: 'dv_1' })
    const wiped: string[] = []
    client.onWiped((msg) => wiped.push(msg))
    await expect(client.loadSession()).resolves.toBe('anonymous')
    expect(wiped).toHaveLength(1)
    expect(onWipe).toHaveBeenCalledTimes(1)
    expect(store.data.size).toBe(0)
  })

  it('带着已被擦除的设备 ID 登录：先擦除再把错误交给登录页；再登录不带旧设备 ID', async () => {
    const bodies: Array<{ device: { id?: string } }> = []
    let first = true
    vi.stubGlobal('fetch', vi.fn(async (_input: string, init?: RequestInit) => {
      bodies.push(JSON.parse(String(init?.body)))
      if (first) {
        first = false
        return Response.json({ err: { code: 'device_wiped', msg: '本设备的数据已被管理员清除，请重新登录', details: {} } }, { status: 403 })
      }
      return Response.json(loginOkBody({ device_id: 'dv_new' }))
    }))
    const onWipe = vi.fn(async () => {})
    const { client, store } = desktopClient({ onWipe })
    store.data.set('im.device_id', 'dv_old')
    await expect(client.login('IT0021', 'Test1234')).rejects.toMatchObject({ code: 'device_wiped' })
    expect(onWipe).toHaveBeenCalledTimes(1)
    expect(store.data.has('im.device_id')).toBe(false)
    await expect(client.login('IT0021', 'Test1234')).resolves.toBe('ok')
    expect(bodies.map((b) => b.device.id)).toEqual(['dv_old', undefined])
    expect(store.data.get('im.device_id')).toBe('dv_new')
  })
})

describe('刷新令牌', () => {
  it('桌面端刷新时连不上服务器：保留令牌和登录状态，30 秒后再试；服务端拒绝才回登录页', async () => {
    vi.useFakeTimers()
    try {
      let mode: 'down' | 'ok' | 'reject' = 'down'
      vi.stubGlobal('fetch', vi.fn(async (input: string) => {
        const path = new URL(input, 'http://x').pathname
        if (path === '/api/v1/auth/login') return Response.json(loginOkBody({ access_expires_in: 301 }))
        if (path === '/api/v1/auth/me') return Response.json({ id: 9, username: 'IT0021', display_name: '王强', must_change_password: false, roles: [] })
        if (mode === 'down') throw new TypeError('Failed to fetch')
        if (mode === 'reject') return Response.json({ err: { code: 'unauthorized', msg: '登录已失效', details: {} } }, { status: 401 })
        return Response.json({ access_token: 'at_2', access_expires_in: 7200, refresh_token: 'rt_2', refresh_expires_in: 2592000 })
      }))
      const { client, store } = desktopClient()
      const expired = vi.fn()
      client.onSessionExpired(expired)
      await client.login('IT0021', 'Test1234')
      await vi.advanceTimersByTimeAsync(1000) // 到期前 5 分钟刷新
      expect(client.user?.username).toBe('IT0021')
      expect(store.data.get('im.refresh')).toEqual({ refresh_token: 'rt_test', device_id: 'dv_test' })
      mode = 'ok'
      await vi.advanceTimersByTimeAsync(30_000)
      expect(store.data.get('im.refresh')).toEqual({ refresh_token: 'rt_2', device_id: 'dv_test' })
      expect(expired).not.toHaveBeenCalled()
      mode = 'reject'
      await vi.advanceTimersByTimeAsync(6_900_000)
      expect(expired).toHaveBeenCalledTimes(1)
      expect(client.state).toBe('anonymous')
      expect(store.data.has('im.refresh')).toBe(false)
      expect(store.data.get('im.device_id')).toBe('dv_test') // 退出登录不删设备 ID
    } finally {
      vi.useRealTimers()
    }
  })

  it('启动时恢复会话连不上服务器：留在登录页，保留刷新令牌', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => {
      throw new TypeError('Failed to fetch')
    }))
    const { client, store } = desktopClient()
    store.data.set('im.refresh', { refresh_token: 'rt_1', device_id: 'dv_1' })
    await expect(client.loadSession()).resolves.toBe('anonymous')
    expect(store.data.get('im.refresh')).toEqual({ refresh_token: 'rt_1', device_id: 'dv_1' })
  })
})
