import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { WsTransport, type WsStatus } from './ws'
import { MockSocket } from './test-socket'

function transport(): WsTransport {
  return new WsTransport({
    url: () => 'ws://x/ws',
    authFrame: () => ({ t: 'auth', d: { token: 'at_1' } }),
    onPush: () => undefined,
    onKicked: () => undefined,
    onAuthFailed: async () => true,
    onStatus: () => undefined,
    socketFactory: (url) => new MockSocket(url) as unknown as WebSocket,
    random: () => 0,
  })
}

function online(t: WsTransport): MockSocket {
  t.start()
  const socket = MockSocket.instances.at(-1)!
  socket.open()
  socket.receive({ t: 'res', id: socket.sent[0]!.id, ok: true, d: { ping_interval: 25 } })
  return socket
}

describe('keepalive：页面隐藏后定时器被节流时由桌面端定时调用', () => {
  beforeEach(() => {
    MockSocket.instances.length = 0
    vi.useFakeTimers()
  })
  afterEach(() => vi.useRealTimers())

  it('离上次发帧满 25 秒才补发心跳；任何帧都算', () => {
    const t = transport()
    const socket = online(t)
    const start = Date.now()
    t.keepalive(start + 10_000)
    expect(socket.sent.map((f) => f.t)).toEqual(['auth'])
    t.keepalive(start + 25_000)
    expect(socket.sent.map((f) => f.t)).toEqual(['auth', 'ping'])
    // 刚补发过，下一次 Rust 的定时到来前不重复发
    t.keepalive(start + 30_000)
    expect(socket.sent.map((f) => f.t)).toEqual(['auth', 'ping'])
    // 30 秒时发过一个请求帧：从那时起再满 25 秒才补心跳（只改时钟，不触发定时器）
    vi.setSystemTime(start + 30_000)
    void t.request('conv.read', { conv_id: 1 }).catch(() => undefined)
    t.keepalive(start + 50_000)
    expect(socket.sent.map((f) => f.t)).toEqual(['auth', 'ping', 'conv.read'])
    t.keepalive(start + 55_000)
    expect(socket.sent.map((f) => f.t)).toEqual(['auth', 'ping', 'conv.read', 'ping'])
    t.stop()
  })

  it('断线后重连的定时被节流：重连时间到了就立即重连，没到不提前', () => {
    const t = transport()
    const socket = online(t)
    socket.close(1001)
    expect(MockSocket.instances).toHaveLength(1)
    const closedAt = Date.now()
    t.keepalive(closedAt + 500)
    expect(MockSocket.instances).toHaveLength(1)
    t.keepalive(closedAt + 1_000)
    expect(MockSocket.instances).toHaveLength(2)
    // 原来的定时器已撤掉，不会再多连一次
    vi.advanceTimersByTime(5_000)
    expect(MockSocket.instances).toHaveLength(2)
    t.stop()
  })

  it('停止后不再发帧、不再重连', () => {
    const t = transport()
    const socket = online(t)
    t.stop()
    t.keepalive(Date.now() + 60_000)
    expect(socket.sent.map((f) => f.t)).toEqual(['auth'])
    expect(MockSocket.instances).toHaveLength(1)
  })
})

describe('连不上服务端满 30 秒进入降级（docs/design/降级状态机.md §1.2）', () => {
  const statuses: WsStatus[] = []
  const retries: number[] = []
  /** 每次建连怎么回应：refuse 马上被拒绝，hang 一直没有结果，accept 连上并认证。 */
  let server: 'refuse' | 'hang' | 'accept' | 'unauthorized'

  function start(): WsTransport {
    const t = new WsTransport({
      url: () => 'ws://x/ws',
      authFrame: () => ({ t: 'auth', d: {} }),
      onPush: () => undefined,
      onKicked: () => undefined,
      onAuthFailed: async () => true,
      onStatus: (s) => statuses.push(s),
      onRetry: (n) => retries.push(n),
      random: () => 0,
      socketFactory: (url) => {
        const socket = new MockSocket(url)
        void Promise.resolve().then(() => {
          if (server === 'refuse') socket.close(1006)
          if (server === 'hang' || server === 'refuse') return
          socket.open()
          const ok = server === 'accept'
          socket.receive({ t: 'res', id: socket.sent[0]!.id, ok, ...(ok ? { d: {} } : { err: { code: 'unauthorized', msg: '' } }) })
          if (!ok) socket.close(4001)
        })
        return socket as unknown as WebSocket
      },
    })
    t.start()
    return t
  }
  const last = () => MockSocket.instances.at(-1)!
  const wait = (ms: number) => vi.advanceTimersByTimeAsync(ms)

  beforeEach(() => {
    MockSocket.instances.length = 0
    statuses.length = 0
    retries.length = 0
    server = 'accept'
    vi.useFakeTimers()
  })
  afterEach(() => vi.useRealTimers())

  it('停服务进程、端口马上拒绝：重连很快失败多少次都不重新计时，30 秒时进入降级并一直保持', async () => {
    const t = start()
    await wait(100_000)
    server = 'refuse'
    last().close(1001)
    await wait(29_999)
    expect(t.status).toBe('reconnecting')
    await wait(1)
    expect(t.status).toBe('degraded')
    // 之后照常每 5 秒重试，不会在 reconnecting 和 degraded 之间来回跳
    const before = MockSocket.instances.length
    await wait(60_000)
    expect(MockSocket.instances.length - before).toBe(12)
    expect(statuses).toEqual(['online', 'reconnecting', 'degraded'])
    expect(t.retries).toBe(retries.at(-1))
    server = 'accept'
    await wait(5_000)
    expect(statuses.at(-1)).toBe('online')
    expect(t.retries).toBe(0)
    t.stop()
  })

  it('服务器没有任何回应（建连一直挂着）：一次最多等 10 秒，同样 30 秒进入降级', async () => {
    const t = start()
    await wait(1_000)
    server = 'hang'
    last().close(1006)
    await wait(29_999)
    expect(t.status).toBe('reconnecting')
    expect(MockSocket.instances.length).toBeGreaterThanOrEqual(3)
    await wait(1)
    expect(t.status).toBe('degraded')
    t.stop()
  })

  it('断电、拔网线收不到关闭通知：心跳 5 秒没有回音就算断开，最多 35 秒进入降级', async () => {
    const t = start()
    await wait(0)
    last().pong = false
    server = 'hang'
    await wait(29_999) // 25 秒时发出心跳，30 秒时发现没有回音
    expect(t.status).toBe('online')
    await wait(1)
    expect(t.status).toBe('reconnecting')
    await wait(5_000)
    expect(t.status).toBe('degraded')
    t.stop()
  })

  it('30 秒内连上：不进入降级，下一次断开重新计时', async () => {
    const t = start()
    await wait(0)
    for (let i = 0; i < 3; i++) {
      server = 'refuse'
      last().close(1006)
      await wait(20_000)
      server = 'accept'
      await wait(5_000)
      expect(t.status).toBe('online')
    }
    expect(statuses).not.toContain('degraded')
    t.stop()
  })

  it('等的时候系统对时把时钟往回拨：重新定时，照样进入降级', async () => {
    const t = start()
    await wait(0)
    server = 'refuse'
    last().close(1006)
    await wait(10_000)
    vi.setSystemTime(Date.now() - 20)
    await wait(21_000)
    expect(t.status).toBe('degraded')
    t.stop()
  })

  it('连上了但认证被拒：服务端是通的，不进入降级', async () => {
    const t = start()
    await wait(0)
    server = 'unauthorized'
    last().close(1006)
    await wait(120_000)
    expect(statuses).not.toContain('degraded')
    t.stop()
  })

  it('立即重试：不等间隔马上连一次；在线时、正在连时点了没有作用', async () => {
    const t = start()
    await wait(0)
    t.retryNow()
    expect(MockSocket.instances).toHaveLength(1)
    server = 'refuse'
    last().close(1006)
    await wait(40_000)
    server = 'hang'
    const before = MockSocket.instances.length
    t.retryNow()
    t.retryNow()
    expect(MockSocket.instances).toHaveLength(before + 1)
    t.stop()
  })

  it('电脑睡眠后唤醒：不会一醒来就进入降级，重新给 30 秒', async () => {
    const t = start()
    await wait(0)
    server = 'refuse'
    last().close(1006)
    await wait(10_000)
    vi.setSystemTime(Date.now() + 8 * 3600_000)
    t.keepalive()
    expect(t.status).toBe('reconnecting')
    await wait(29_000)
    expect(t.status).toBe('reconnecting')
    await wait(1_000)
    expect(t.status).toBe('degraded')
    t.stop()
  })

  it('窗口在托盘里、定时器被推迟：桌面端定时唤醒时到点就进入降级', async () => {
    const t = start()
    await wait(0)
    server = 'hang'
    last().close(1006)
    t.keepalive(Date.now() + 29_000)
    expect(t.status).not.toBe('degraded')
    t.keepalive(Date.now() + 31_000)
    expect(t.status).toBe('degraded')
    t.stop()
  })
})
