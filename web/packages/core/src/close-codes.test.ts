import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createClient, type UpgradeInfo } from './index'
import { MockSocket } from './test-socket'
import { loginOkBody, mockFetch } from './test-fetch'

const socketFactory = (url: string) => new MockSocket(url) as unknown as WebSocket
const last = () => MockSocket.instances.at(-1)!

function accept(socket = last()): MockSocket {
  socket.open()
  socket.receive({ t: 'res', id: socket.sent[0]!.id, ok: true, d: {} })
  return socket
}

async function signIn() {
  vi.stubGlobal('fetch', mockFetch({
    '/api/v1/auth/login': loginOkBody(),
    '/api/v1/auth/me': { id: 9, username: 'IT0021', display_name: '王强', must_change_password: false, roles: [] },
    '/api/v1/auth/password': {},
  }))
  const client = createClient({ clientVersion: '0.1.0', socketFactory, random: () => 0 })
  await client.login('IT0021', 'Test1234')
  return client
}

beforeEach(() => {
  MockSocket.instances.length = 0
  localStorage.clear()
  vi.useFakeTimers()
})
afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

describe('4010：客户端版本过低', () => {
  const details = { min_version: '1.0.2', latest_version: '1.0.4', download_url: 'https://im.example/api/v1/client/files/im-desktop_1.0.4_x64.msi' }

  it('不再重连，状态变为版本过低，把服务端给的版本交给界面', async () => {
    const client = await signIn()
    const infos: UpgradeInfo[] = []
    client.onUpgradeRequired((info) => infos.push(info))
    const socket = last()
    socket.open()
    socket.receive({ t: 'res', id: socket.sent[0]!.id, ok: false, err: { code: 'client_upgrade_required', msg: '当前版本过低，请升级到 1.0.4 后使用', details } })
    socket.close(4010)
    await vi.advanceTimersByTimeAsync(120_000)
    client.keepalive()
    expect(MockSocket.instances).toHaveLength(1)
    expect(client.state).toBe('upgrade-required')
    expect(infos).toEqual([details])
    expect(client.user?.id).toBe(9) // 不退出登录，升级后接着用
  })

  it('按错误码判断：关闭码在路上丢了（1006）也不重连；只有关闭码、没有响应也认', async () => {
    const client = await signIn()
    const socket = last()
    socket.open()
    socket.receive({ t: 'res', id: socket.sent[0]!.id, ok: false, err: { code: 'client_upgrade_required', msg: '当前版本过低' } })
    socket.close(1006)
    await vi.advanceTimersByTimeAsync(60_000)
    expect(MockSocket.instances).toHaveLength(1)
    expect(client.state).toBe('upgrade-required')

    MockSocket.instances.length = 0
    const other = await signIn()
    last().open()
    last().close(4010)
    await vi.advanceTimersByTimeAsync(60_000)
    expect(MockSocket.instances).toHaveLength(1)
    expect(other.state).toBe('upgrade-required')
  })
})

describe('4009：同一设备在别处建立了新连接', () => {
  it('状态变为已被替换，不自动重连；点重新连接才连，连上后恢复', async () => {
    const client = await signIn()
    const states: string[] = []
    client.onStateChange((s) => states.push(s))
    accept().close(4009)
    expect(client.state).toBe('replaced')
    await vi.advanceTimersByTimeAsync(120_000)
    client.keepalive()
    expect(MockSocket.instances).toHaveLength(1)
    client.reconnect()
    expect(MockSocket.instances).toHaveLength(2)
    accept()
    expect(client.state).toBe('online')
    expect(states).toEqual(['online', 'replaced', 'connecting', 'online'])
  })

  it('两个页面：只有点了的那个连上，另一个停在已断开，不会互相抢', async () => {
    const a = await signIn()
    const socketA = accept()
    const b = await signIn()
    socketA.close(4009)
    const socketB = accept()
    a.reconnect()
    socketB.close(4009)
    accept()
    await vi.advanceTimersByTimeAsync(300_000)
    expect([a.state, b.state]).toEqual(['online', 'replaced'])
    expect(MockSocket.instances).toHaveLength(3)
  })

  it('只有断开后才能手动重连：在线时点了不会多连一条', async () => {
    const client = await signIn()
    accept()
    client.reconnect()
    expect(MockSocket.instances).toHaveLength(1)
  })

  it('本页自己换了新连接，旧连接晚到的 4009 不影响新连接', async () => {
    const client = await signIn()
    const old = accept()
    await client.changePassword('Test1234', 'NewPass123')
    accept()
    old.close(4009)
    expect(client.state).toBe('online')
    await vi.advanceTimersByTimeAsync(25_000)
    expect(last().sent.map((f) => f.t)).toEqual(['auth', 'ping']) // 心跳没有被一起停掉
  })
})

describe('其他关闭码照旧', () => {
  it('网络断开、服务端重启、心跳超时：1 秒后重连', async () => {
    for (const code of [1006, 1001, 4000, 4008]) {
      MockSocket.instances.length = 0
      const client = await signIn()
      accept().close(code)
      await vi.advanceTimersByTimeAsync(1_000)
      expect(MockSocket.instances).toHaveLength(2)
      expect(client.state).toBe('reconnecting')
      accept()
      expect(client.state).toBe('online')
    }
  })
})

describe('补传中（resyncing）', () => {
  it('认证成功时还有没补传的消息：先是补传中，请求照常能发，补传完才算在线', async () => {
    const client = await signIn()
    const states: string[] = []
    client.onStateChange((s) => states.push(s))
    accept()
    let pending = true
    client.setResyncGate(() => pending)
    last().close(1006)
    await vi.advanceTimersByTimeAsync(1_000)
    const socket = accept()
    expect(client.state).toBe('resyncing')
    void client.wsRequest('sync.offline', { items: [] }).catch(() => undefined)
    expect(socket.sent.at(-1)?.t).toBe('sync.offline')
    // 补传到一半又断开：回到重连，再连上还是补传中
    socket.close(1006)
    await vi.advanceTimersByTimeAsync(1_000)
    accept()
    pending = false
    client.resyncDone()
    client.resyncDone()
    expect(states).toEqual(['online', 'reconnecting', 'resyncing', 'reconnecting', 'resyncing', 'online'])
  })

  it('直连端口开始监听后，auth 才带本机地址和端口', async () => {
    const client = await signIn()
    expect(accept().sent[0]!.d).not.toHaveProperty('lan_addrs')
    client.setLan({ lan_addrs: ['10.1.20.37'], p2p_port: 47100 })
    last().close(1006)
    await vi.advanceTimersByTimeAsync(1_000)
    expect(accept().sent[0]!.d).toMatchObject({ lan_addrs: ['10.1.20.37'], p2p_port: 47100 })
  })
})
