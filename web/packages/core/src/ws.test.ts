import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { WsTransport } from './ws'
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
