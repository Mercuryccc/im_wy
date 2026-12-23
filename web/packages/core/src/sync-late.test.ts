import type { Frame } from '@im/protocol'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { compareMessageOrder } from './hlc'
import { createMemorySyncStore, type StoredConversation, type StoredMessage } from './store-adapter'
import { SyncEngine } from './sync'

/** 停机恢复后，晚补传的消息：序号最大、时间却早（同步规则 §2.1）。时间用小数字，越大越晚。 */
const m = (conv: number, seq: number, at: number, origin = 'online'): StoredMessage =>
  ({ conv_id: conv, id: `c${conv}-${seq}`, seq, sender_kind: 'user', sender_id: 17, kind: 'text', content: { text: '' }, hlc: String(at), created_at: '', origin }) as StoredMessage

function setup() {
  const msgs = new Map<number, StoredMessage[]>()
  const s = { state: 'online', pulls: [] as number[], syncs: 0, fail: undefined as ((conv: number) => boolean | Promise<boolean>) | undefined }
  const push = new Set<(f: Frame) => void>()
  const states = new Set<(v: string) => void>()
  const snapshot = (id: number): StoredConversation => {
    const list = msgs.get(id)!
    return { id, type: 'group', max_seq: list.at(-1)!.seq!, joined_seq: 0, unread: 0, read_seq: list.at(-1)!.seq!, last_msg: list.at(-1) } as StoredConversation
  }
  const wsRequest = async (t: string, d: { conv_id: number; after_seq: number; limit: number }): Promise<unknown> => {
    if (t === 'sync.convs') return (s.syncs += 1), { items: [...msgs.keys()].map(snapshot) }
    if (t !== 'sync.msgs') return {}
    if (s.state !== 'online') throw new Error('连接已断开')
    s.pulls.push(d.conv_id)
    if (await s.fail?.(d.conv_id)) throw new Error('请求超时')
    const rest = msgs.get(d.conv_id)!.filter((x) => x.seq! > d.after_seq)
    return { items: rest.slice(0, d.limit), has_more: rest.length > d.limit }
  }
  const client = {
    user: { id: 9 },
    get state() {
      return s.state
    },
    wsRequest,
    onPush: (cb: (f: Frame) => void) => (push.add(cb), () => push.delete(cb)),
    onStateChange: (cb: (v: string) => void) => (states.add(cb), () => states.delete(cb)),
  } as unknown as ConstructorParameters<typeof SyncEngine>[0]['client']
  const store = createMemorySyncStore(compareMessageOrder)
  const engine = new SyncEngine({ client, store, random: () => 0, fetchConversation: async (id) => snapshot(id) })
  const go = (state: string) => {
    s.state = state
    for (const cb of states) cb(state)
  }
  const last = async (id: number) => ((await store.getConversation(id))?.last_msg as StoredMessage | undefined)?.id
  /** 在线时来了一条：服务端存下并推送。 */
  const arrive = (msg: StoredMessage) => {
    msgs.get(msg.conv_id)!.push(msg)
    for (const cb of push) cb({ t: 'msg.push', d: msg } as Frame)
  }
  return { s, msgs, store, engine, go, last, arrive, snapshot }
}

/** 桌面端的本地库：一把锁，每次读写都要排队等 ms 毫秒。 */
function slow(store: ReturnType<typeof createMemorySyncStore>, ms: number): void {
  let queue: Promise<unknown> = Promise.resolve()
  for (const [name, fn] of Object.entries(store) as Array<[string, unknown]>) {
    if (typeof fn !== 'function') continue
    Object.assign(store, {
      [name]: (...args: unknown[]) => {
        const done = queue.then(() => new Promise((r) => setTimeout(r, ms))).then(() => fn.apply(store, args) as unknown)
        queue = done.catch(() => {})
        return done
      },
    })
  }
}

const run = (ms = 0) => vi.advanceTimersByTimeAsync(ms)
beforeEach(() => void vi.useFakeTimers())
afterEach(() => void vi.useRealTimers())

describe('后台拉齐最后一条是补传的会话', () => {
  /** n 个会话，各 size 条，最后一条是晚补传的。 */
  const many = (n: number, size: number) => {
    const o = setup()
    for (let id = 1; id <= n; id += 1) o.msgs.set(id, [...Array.from({ length: size - 1 }, (_, i) => m(id, i + 1, 100 + i)), m(id, size, 50, 'p2p')])
    return o
  }

  it('一页只通知一次列表和消息，不是每条一次', async () => {
    const { engine, last } = many(5, 220)
    const seen = { list: 0, msgs: [] as number[] }
    engine.onConversations(() => (seen.list += 1))
    engine.onMessages((id) => seen.msgs.push(id))
    engine.start()
    await run()
    for (let id = 1; id <= 5; id += 1) expect(await last(id)).toBe(`c${id}-219`)
    expect(seen).toEqual({ list: 6, msgs: [1, 2, 3, 4, 5] })
  })

  it('一个会话出错只跳过它：后面的照样拉齐，出错的 5 秒后再试', async () => {
    const { s, engine, last } = many(4, 3)
    let broken = true
    s.fail = (id) => id === 1 && broken
    engine.start()
    await run()
    expect(s.pulls).toEqual([1, 2, 3, 4])
    expect([await last(1), await last(2), await last(4)]).toEqual(['c1-3', 'c2-2', 'c4-2'])
    broken = false
    await run(4_900)
    expect(s.pulls).toHaveLength(4)
    await run(200)
    expect([s.pulls.slice(4), await last(1)]).toEqual([[1], 'c1-2'])
    await run(120_000)
    expect(s.pulls).toHaveLength(5)
  })

  it('一直出错：再试两次就停；断线、退出登录后不再试，重新连上从头来', async () => {
    const { s, engine, go, last } = many(2, 3)
    s.fail = (id) => id === 1
    engine.start()
    await run(600_000)
    expect(s.pulls).toEqual([1, 2, 1, 1])
    s.pulls.length = 0
    go('reconnecting')
    go('online')
    await run(1_000)
    expect(s.pulls).toEqual([1])
    go('reconnecting')
    await run(60_000)
    expect(s.pulls).toEqual([1])
    s.fail = undefined
    go('online')
    await run()
    expect([s.pulls, await last(1)]).toEqual([[1, 1], 'c1-2'])
    go('reconnecting')
    s.fail = () => true
    go('online')
    engine.stop()
    s.pulls.length = 0
    await run(60_000)
    expect(s.pulls).toEqual([])
  })

  it('拉的途中断线：后面的不再发请求', async () => {
    const { s, engine, go } = many(4, 3)
    s.fail = (id) => id === 2 && (go('reconnecting'), true)
    engine.start()
    await run(60_000)
    expect(s.pulls).toEqual([1, 2])
  })

  it('打开会话正在拉的那次失败了：后台隔一会再拉', async () => {
    const { s, engine, last } = many(3, 3)
    s.fail = (id) => id === 2 && new Promise((r) => setTimeout(() => r(true), 15_000))
    engine.start()
    const opened = engine.openConversation(2).catch(() => 'failed')
    await run(15_000)
    expect(await opened).toBe('failed')
    s.fail = undefined
    await run(5_100)
    expect([await last(1), await last(2), await last(3)]).toEqual(['c1-2', 'c2-2', 'c3-2'])
    expect(s.pulls.filter((id) => id === 2)).toHaveLength(2)
  })

  it('拉的时候又对账了一次，上一轮那次失败：照样再试', async () => {
    const { s, engine, last } = many(1, 3)
    s.fail = () => new Promise((r) => setTimeout(() => r(true), 15_000))
    engine.start()
    await run(1_000)
    await engine.reconcile()
    s.fail = undefined
    await run(20_000)
    expect([s.pulls, await last(1)]).toEqual([[1, 1], 'c1-2'])
  })
})

describe('几处同时在写（桌面端的本地库是异步的）', () => {
  it('谁写完谁通知，别的会话来的新消息不等补拉写完', async () => {
    const { msgs, store, engine, arrive, last } = setup()
    msgs.set(1, [...Array.from({ length: 99 }, (_, i) => m(1, i + 1, 100 + i)), m(1, 100, 50, 'p2p')])
    msgs.set(2, [m(2, 1, 100), m(2, 2, 200)])
    msgs.set(3, [m(3, 1, 100)])
    const put = store.putMessage.bind(store)
    vi.spyOn(store, 'putMessage').mockImplementation(async (msg) => {
      await new Promise((r) => setTimeout(r, 10))
      await put(msg)
    })
    const seen: string[] = []
    engine.onConversations(() => seen.push('列表'))
    engine.onMessages((id) => seen.push(`消息 ${id}`))
    engine.start()
    await run(100)
    void engine.openConversation(2)
    arrive(m(3, 2, 300))
    seen.length = 0
    await run(200) // 会话 1 还在写：100 条要一秒
    expect(await last(3)).toBe('c3-2')
    expect(seen).toContain('消息 3')
    expect(seen).toContain('消息 2')
    expect(seen).toContain('列表')
    expect(seen).not.toContain('消息 1')
    await run(2_000)
    expect(seen.filter((x) => x === '消息 1')).toHaveLength(1)
    expect(await last(1)).toBe('c1-99')
  })
})

describe('已经拉齐的会话，最后一条始终是本机最晚的那条', () => {
  /** 一个拉齐了的会话：两条，最晚的是 c1-2。 */
  const filled = async () => {
    const o = setup()
    o.msgs.set(1, [m(1, 1, 100), m(1, 2, 200)])
    o.engine.start()
    await run()
    await o.engine.openConversation(1)
    return o
  }

  it('本机有没发出去的消息，点开会话又取一次会话对象', async () => {
    const { store, engine, arrive, last, snapshot } = await filled()
    const failed = { ...m(1, 0, 300), id: 'failed', seq: undefined, sender_id: 9 }
    await store.putMessage(failed)
    await store.putConversation({ id: 1, last_msg: failed })
    arrive(m(1, 3, 50, 'p2p'))
    await run()
    await engine.putConversation(snapshot(1))
    expect(await last(1)).toBe('failed')
    await engine.reconcile()
    expect(await last(1)).toBe('failed')
  })

  it('从列表移除过的群，因为晚补传又出现', async () => {
    const { store, arrive, last } = await filled()
    await store.removeConversation(1)
    arrive(m(1, 3, 50, 'p2p'))
    await run()
    expect(await last(1)).toBe('c1-2')
  })

  it('会话对象先到、推送后到', async () => {
    const { engine, msgs, arrive, last, snapshot } = await filled()
    const late = m(1, 3, 50, 'p2p')
    await engine.putConversation({ ...snapshot(1), max_seq: 3, last_msg: late })
    expect(await last(1)).toBe('c1-3') // 本机还没有这一条，先用服务端给的
    arrive(late)
    await run()
    expect([msgs.get(1)!.length, await last(1)]).toEqual([3, 'c1-2'])
  })

  it('本机的消息已经按保留期清掉：用服务端给的，不会变成空的', async () => {
    const { store, engine, arrive, last, snapshot } = await filled()
    arrive(m(1, 3, 50, 'p2p'))
    await run()
    vi.spyOn(store, 'listMessages').mockResolvedValue([])
    await engine.putConversation(snapshot(1))
    expect(await last(1)).toBe('c1-3')
  })

  it('在线时连着来一批更晚的补传：直接换上，不读整个会话', async () => {
    const { s, store, arrive, last } = await filled()
    const read = vi.spyOn(store, 'listMessages')
    s.pulls.length = 0
    for (let i = 3; i <= 40; i += 1) {
      arrive(m(1, i, 300 + i, 'p2p'))
      await run(5)
    }
    expect([await last(1), read.mock.calls.length, s.pulls.length]).toEqual(['c1-40', 0, 0])
  })
})

describe('本地库写得慢时断线重连', () => {
  /** 会话 1 拉齐了 10 条以后，一批推送来得比写得快：各自补拉，写入排着队。 */
  const flood = async () => {
    const o = setup()
    o.msgs.set(1, Array.from({ length: 10 }, (_, i) => m(1, i + 1, 100 + i)))
    o.engine.start()
    await run()
    await o.engine.openConversation(1)
    await o.engine.closeConversation()
    slow(o.store, 1)
    for (let i = 11; i <= 50; i += 1) {
      o.arrive(m(1, i, 100 + i))
      await run(3)
    }
    return o
  }
  const missingIn = async (o: ReturnType<typeof setup>) => {
    const list = o.store.listMessages(1)
    await run(5)
    const have = new Set((await list).map((x) => x.id))
    return o.msgs.get(1)!.filter((x) => !have.has(x.id)).map((x) => x.id)
  }

  it('重连后新来那条的补拉失败：local_max_seq 不越过缺口，断线期间的消息之后仍能补回来', async () => {
    const o = await flood()
    o.go('reconnecting')
    o.msgs.get(1)!.push(m(1, 51, 151), m(1, 52, 152), m(1, 53, 153))
    await run(300)
    o.s.fail = () => true
    o.go('online')
    o.arrive(m(1, 54, 154))
    await run(60_000)
    expect(await missingIn(o)).toEqual(['c1-51', 'c1-52', 'c1-53'])
    o.s.fail = undefined
    o.arrive(m(1, 55, 155))
    await run(5_000)
    expect(await missingIn(o)).toEqual([])
    expect(o.s.pulls.length).toBeGreaterThan(2)
  })

  it('写到一半退出登录：余下的不再写，清空后的本地库里没有上一个人的消息', async () => {
    const o = setup()
    o.msgs.set(1, Array.from({ length: 50 }, (_, i) => m(1, i + 1, 100 + i)))
    o.engine.start()
    await run()
    slow(o.store, 1)
    void o.engine.openConversation(1)
    await run(100)
    o.engine.stop()
    await run(5_000)
    const left = Promise.all([o.store.listMessages(1), o.store.getLocalMaxSeq(1)])
    await run(10)
    expect(await left).toEqual([[], undefined])
  })

  it('对账结果还没写完就断线：重连后重新对账，断线期间新建的会话不会被旧的那次删掉', async () => {
    const o = setup()
    for (let id = 1; id <= 100; id += 1) o.msgs.set(id, [m(id, 1, 100)])
    slow(o.store, 2)
    o.engine.start()
    await run(500)
    o.go('reconnecting')
    o.msgs.get(1)!.push(m(1, 2, 200))
    const old = [...o.msgs]
    o.msgs.clear()
    for (const [id, list] of [[101, [m(101, 1, 300)]] as const, ...old]) o.msgs.set(id, [...list]) // 新会话排在最前
    await run(100)
    o.go('online')
    await run(20_000)
    const got = Promise.all([o.last(1), o.last(101)])
    await run(10)
    expect([o.s.syncs, ...(await got)]).toEqual([2, 'c1-2', 'c101-1'])
  })

  it('写对账结果时新加进来的会话不会被删掉', async () => {
    const o = setup()
    for (let id = 1; id <= 50; id += 1) o.msgs.set(id, [m(id, 1, 100)])
    slow(o.store, 2)
    o.engine.start()
    await run(100)
    o.msgs.set(51, [])
    o.arrive(m(51, 1, 300))
    await run(10_000)
    const got = o.last(51)
    await run(10)
    expect(await got).toBe('c51-1')
  })

  it('拉取的一页还没写完就断线：重连后再拉一次', async () => {
    const o = setup()
    o.msgs.set(1, [...Array.from({ length: 99 }, (_, i) => m(1, i + 1, 100 + i)), m(1, 100, 50, 'p2p')])
    slow(o.store, 1)
    o.engine.start()
    await run(200)
    expect(o.s.pulls).toEqual([1])
    o.go('reconnecting')
    o.msgs.get(1)!.push(m(1, 101, 300), m(1, 102, 60, 'p2p'))
    await run(100)
    o.go('online')
    await run(20_000)
    const got = o.last(1)
    await run(10)
    expect([await got, await missingIn(o)]).toEqual(['c1-101', []])
  })

  it('几次补拉重叠、中途又取到更新的会话对象：先写完的那次还没拉齐，最后一条仍是最晚的', async () => {
    for (let at = 20; at <= 120; at += 20) {
      const o = setup()
      o.msgs.set(1, [m(1, 1, 100)])
      o.engine.start()
      await run()
      await o.engine.openConversation(1)
      slow(o.store, 1)
      for (let i = 2; i <= 40; i += 1) {
        o.arrive(i % 10 === 5 ? m(1, i, 100 + i) : m(1, i, 10 + i, 'p2p')) // 最晚的在线消息是第 35 条
        await run(3)
        if (i * 3 === at + (at % 3 ? 3 - (at % 3) : 0)) void o.engine.putConversation(o.snapshot(1))
      }
      await run(30_000)
      const got = o.last(1)
      await run(10)
      expect([at, await got, await missingIn(o)]).toEqual([at, 'c1-35', []])
    }
  })
})
