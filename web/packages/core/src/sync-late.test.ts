import type { Frame } from '@im/protocol'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { compareMessageOrder } from './hlc'
import { createMemorySyncStore, type StoredConversation, type StoredMessage } from './store-adapter'
import { SyncEngine } from './sync'

/** 停机恢复后，晚补传的消息：序号最大、时间却早（同步规则 §2.1）。时间用小数字，越大越晚。 */
const m = (conv: number, seq: number, at: number, origin = 'online'): StoredMessage =>
  ({ conv_id: conv, id: `c${conv}-${seq}`, seq, sender_kind: 'user', sender_id: 17, kind: 'text', content: { text: '' }, hlc: String(at), created_at: '', origin }) as StoredMessage

function setup(prefetch = false) {
  const msgs = new Map<number, StoredMessage[]>()
  const s = { state: 'online', pulls: [] as number[], syncs: 0, sent: [] as string[], hold: undefined as (() => Promise<void>) | undefined, convs: undefined as (() => unknown) | undefined, fail: undefined as ((conv: number) => boolean | Promise<boolean>) | undefined }
  const push = new Set<(f: Frame) => void>()
  const states = new Set<(v: string) => void>()
  const snapshot = (id: number): StoredConversation => {
    const list = msgs.get(id)!
    return { id, type: 'group', max_seq: list.at(-1)?.seq ?? 0, joined_seq: 0, unread: 0, read_seq: list.at(-1)?.seq ?? 0, last_msg: list.at(-1) } as StoredConversation
  }
  const wsRequest = async (t: string, d: { conv_id: number; after_seq: number; limit: number; id: string }): Promise<unknown> => {
    if (t === 'sync.convs') {
      s.syncs += 1
      const items = [...msgs.keys()].map(snapshot)
      return (await s.convs?.()) ?? { items }
    }
    if (t === 'msg.send') {
      const list = msgs.get(d.conv_id)!
      const seq = (list.at(-1)?.seq ?? 0) + 1
      const msg = { ...m(d.conv_id, seq, 9_000 + seq), id: d.id, sender_id: 9 }
      list.push(msg)
      s.sent.push(d.id)
      await s.hold?.()
      return msg
    }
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
  const engine = new SyncEngine({ client, store, random: () => 0, prefetch, fetchConversation: async (id) => snapshot(id) })
  const go = (state: string) => {
    s.state = state
    for (const cb of states) cb(state)
  }
  const last = async (id: number) => ((await store.getConversation(id))?.last_msg as StoredMessage | undefined)?.id
  /** 在线时来了一条：服务端存下并推送。 */
  const arrive = (msg: StoredMessage) => {
    msgs.get(msg.conv_id)!.push(msg)
    emit({ t: 'msg.push', d: msg } as Frame)
  }
  const emit = (f: Frame) => push.forEach((cb) => cb(f))
  return { emit, s, msgs, store, engine, go, last, arrive, snapshot }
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

describe('对账后在后台拉齐没打开的会话（桌面端）', () => {
  const three = (prefetch: boolean) => {
    const o = setup(prefetch)
    for (const [id, at] of [[1, 100], [2, 5_000], [3, 3_000]] as const) o.msgs.set(id, Array.from({ length: 250 }, (_, i) => m(id, i + 1, at + i)))
    return o
  }
  const seqs = async (o: ReturnType<typeof setup>, id: number) => (await o.engine.listMessages(id)).map((x) => x.seq!)

  it('第一次登录每个会话取最近 200 条，最近有消息的在前；重连后只补落下的，未读不多加', async () => {
    const o = three(true)
    o.engine.start()
    await run()
    expect(o.s.pulls).toEqual([2, 3, 1])
    for (const id of [1, 2, 3]) expect([(await seqs(o, id))[0], (await seqs(o, id)).length]).toEqual([51, 200])
    o.go('reconnecting')
    for (let i = 251; i <= 253; i += 1) o.msgs.get(3)!.push(m(3, i, 9_000 + i))
    o.s.pulls.length = 0
    o.go('online')
    await run()
    expect([o.s.pulls, (await seqs(o, 3)).length, (await o.engine.getConversation(3))?.unread]).toEqual([[3], 203, 0])
  })

  it('打开着的先拉；拉的途中断线就停，重连后接着拉', async () => {
    const o = three(true)
    o.s.state = 'reconnecting'
    await o.engine.openConversation(1).catch(() => {})
    o.s.state = 'online'
    o.s.fail = (id) => (id === 2 && o.go('reconnecting'), id === 2)
    o.engine.start()
    await run()
    expect(o.s.pulls).toEqual([1, 2])
    o.s.fail = undefined
    o.go('online')
    await run()
    expect(o.s.pulls).toEqual([1, 2, 2, 3])
  })

  it('浏览器端不拉', async () => {
    const o = three(false)
    o.engine.start()
    await run()
    expect(o.s.pulls).toEqual([])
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

describe('对账没成功而连接还在', () => {
  /** 上线过一次，断线时别人发了两条、自己发了一条。 */
  const offline = async () => {
    const o = setup()
    o.msgs.set(1, [m(1, 1, 100)])
    o.msgs.set(2, [m(2, 1, 90)])
    o.engine.start()
    await run()
    o.go('reconnecting')
    o.msgs.get(2)!.push(m(2, 2, 200), m(2, 3, 300))
    const id = await o.engine.sendMessage(1, 'text', { text: '在路上' })
    return { ...o, id }
  }

  it.each(['出错', '一直没有响应'])('%s：隔一会再对账，间隔逐次加长，直到成功；排队的消息发出去', async (how) => {
    const { s, go, last, engine, id } = await offline()
    s.convs = () => (how === '出错' ? Promise.reject(new Error('服务器忙')) : new Promise((_, no) => setTimeout(() => no(new Error('请求超时')), 1)))
    go('online')
    await run(4_900)
    expect(s.syncs).toBe(2)
    await run(200)
    expect(s.syncs).toBe(3)
    await run(600_000)
    expect(s.syncs).toBe(3 + 11) // 10、20、40 秒，之后每 60 秒
    expect([await last(2), s.sent]).toEqual(['c2-1', []])
    s.convs = undefined
    await run(60_000)
    expect([await last(2), s.sent]).toEqual(['c2-3', [id]])
    expect((await engine.listMessages(1)).at(-1)).toMatchObject({ id, seq: 2, local: undefined })
    const done = s.syncs
    await run(600_000)
    expect(s.syncs).toBe(done)
    s.convs = () => Promise.reject(new Error('服务器忙'))
    go('reconnecting')
    go('online')
    await run(5_100)
    expect(s.syncs).toBe(done + 2) // 成功以后从头数
  })

  it('等着再对账时断线、退出登录：不再触发；重连后马上对账', async () => {
    const { s, go, engine } = await offline()
    s.convs = () => Promise.reject(new Error('服务器忙'))
    go('online')
    await run(1_000)
    go('reconnecting')
    await run(60_000)
    expect(s.syncs).toBe(2)
    go('online')
    await run(100)
    expect(s.syncs).toBe(3)
    engine.stop()
    await run(60_000)
    expect(s.syncs).toBe(3)
  })

  it('登录后第一次就失败：列表不会一直是空的', async () => {
    const { s, engine, msgs } = setup()
    msgs.set(1, [m(1, 1, 100)])
    s.convs = () => Promise.reject(new Error('服务器忙'))
    engine.start()
    await run(1_000)
    expect(await engine.listConversations()).toEqual([])
    s.convs = undefined
    await run(5_000)
    expect(await engine.listConversations()).toHaveLength(1)
  })

  it('旧的写到一半时重连，新的那次失败：之后列表完整，排队的消息发出去', async () => {
    const o = setup()
    for (let id = 1; id <= 50; id += 1) o.msgs.set(id, [m(id, 1, 100)])
    slow(o.store, 2)
    o.engine.start()
    await run(150)
    o.go('reconnecting')
    void o.engine.sendMessage(1, 'text', { text: '在路上' })
    await run(100)
    o.s.convs = () => ((o.s.convs = undefined), Promise.reject(new Error('服务器忙')))
    o.go('online')
    await run(20_000)
    const list = o.engine.listConversations()
    await run(10)
    expect([(await list).length, o.s.sent.length]).toEqual([50, 1])
  })
})

describe('没在本机打开过的大群', () => {
  /** 本机有的序号是不是连着的，到第几条。 */
  const range = async (o: ReturnType<typeof setup>) => {
    const list = o.store.listMessages(1)
    await run(5)
    const seqs = (await list).map((x) => x.seq!)
    return { from: seqs[0], to: seqs.at(-1), whole: seqs.length === seqs.at(-1)! - seqs[0]! + 1 }
  }
  const big = (n: number) => {
    const o = setup()
    o.msgs.set(1, Array.from({ length: n }, (_, i) => m(1, i + 1, 100 + i)))
    return o
  }

  it('来一条推送时点开它，推送那次拉到一半失败：之后本机的消息是连续的', async () => {
    const o = big(1000)
    slow(o.store, 0.1)
    o.engine.start()
    await run(100)
    o.arrive(m(1, 1001, 1101))
    await run(1)
    let n = 0
    o.s.fail = () => (n += 1) === 2
    void o.engine.openConversation(1).catch(() => {})
    await run(10_000)
    o.s.fail = undefined
    o.arrive(m(1, 1002, 1102))
    await run(10_000)
    expect(await range(o)).toEqual({ from: 801, to: 1002, whole: true })
  })

  it('第一页写到一半退出程序，之后来了很多条：再登录打开，中间不缺', async () => {
    const o = big(300)
    // 桌面端：退出时只关库
    o.store.close = async () => undefined
    slow(o.store, 1)
    o.engine.start()
    await run(100)
    void o.engine.openConversation(1)
    await run(300)
    o.engine.stop()
    await run(100)
    for (let i = 301; i <= 800; i += 1) o.msgs.get(1)!.push(m(1, i, 100 + i))
    o.engine.start()
    await run(100)
    void o.engine.openConversation(1)
    await run(60_000)
    expect(await range(o)).toEqual({ from: 101, to: 800, whole: true })
  })
})

describe('对账收尾时移除会话', () => {
  /** 3 号从列表移除过，本机还留着，服务端不再返回它，直到来了新消息。 */
  const hidden = async (n: number, wait: number) => {
    const o = setup()
    for (let id = 1; id <= n; id += 1) o.msgs.set(id, [m(id, 1, 100)])
    o.s.convs = async () => {
      const items = [...o.msgs.keys()].map(o.snapshot).filter((c) => c.id !== 3 || c.max_seq > 1)
      await new Promise((r) => setTimeout(r, wait))
      return { items }
    }
    await o.store.putConversation({ ...o.snapshot(3), hidden_seq: 1 })
    o.engine.start()
    await run(1_000)
    await o.store.putConversation({ ...o.snapshot(3), hidden_seq: 1 })
    await o.store.setLocalMaxSeq(3, 1)
    return o
  }
  const listed = async (o: ReturnType<typeof setup>, id: number) => {
    const list = o.engine.listConversations()
    await run(10)
    return (await list).some((c) => c.id === id)
  }

  it('响应在路上时，第一次来消息的单聊：不会被移除', async () => {
    for (let at = 0; at <= 120; at += 10) {
      const o = await hidden(20, 100)
      o.go('reconnecting')
      o.go('online')
      await run(at)
      o.msgs.set(99, [])
      o.arrive(m(99, 1, 300))
      await run(10_000)
      expect([at, await listed(o, 99)]).toEqual([at, true])
      o.engine.stop()
    }
  })

  it('写对账结果时，从列表移除过的会话来了新消息：照常重新出现', async () => {
    for (let at = 0; at <= 300; at += 12) {
      const o = await hidden(20, 20)
      slow(o.store, 1)
      o.go('reconnecting')
      o.go('online')
      await run(at)
      o.arrive(m(3, 2, 300))
      await run(10_000)
      expect([at, await listed(o, 3)]).toEqual([at, true])
      o.engine.stop()
    }
  })

  it('断线时给新建的单聊、移除过的会话发一条：发出去以后在列表里', async () => {
    for (const id of [3, 50]) {
      const o = await hidden(5, 20)
      if (id === 50) {
        o.msgs.set(50, [])
        await o.engine.putConversation({ id: 50, type: 'direct', max_seq: 0, joined_seq: 0, unread: 0 } as StoredConversation)
        const known = o.s.convs!
        o.s.convs = async () => ({ items: ((await known()) as { items: StoredConversation[] }).items.filter((c) => c.max_seq > 0) })
      }
      o.go('reconnecting')
      await o.engine.sendMessage(id, 'text', { text: '在路上' })
      o.go('online')
      await run(10_000)
      expect([id, o.s.sent.length, await listed(o, id)]).toEqual([id, 1, true])
      o.engine.stop()
    }
  })
})

describe('几次补拉重叠', () => {
  it('先入库序号大、时间早的补传消息，再入库序号小、时间晚的在线消息：最后一条是后者', async () => {
    const o = setup()
    o.msgs.set(1, [m(1, 1, 100)])
    o.engine.start()
    await run()
    await o.engine.openConversation(1)
    const first = o.engine.catchUp.bind(o.engine)
    o.msgs.get(1)!.push(m(1, 2, 200), m(1, 3, 50, 'p2p'))
    // 第 3 条先到、第 2 条后到：前一条正在补拉，推送绕过了它
    const store = o.engine as unknown as { applyMessage(x: StoredMessage): Promise<void> }
    await store.applyMessage(m(1, 3, 50, 'p2p'))
    await store.applyMessage(m(1, 2, 200))
    await first(1)
    expect(await o.last(1)).toBe('c1-2')
  })

  it('补拉的响应在撤回之前生成、撤回之后才入库；历史也一样：不写回原文', async () => {
    const o = setup()
    const orig = { ...m(1, 2, 200), content: { text: '原文' } }
    o.msgs.set(1, [m(1, 1, 100), orig])
    o.engine.start()
    await run()
    await o.engine.openConversation(1)
    const recall = { ...m(1, 3, 300), kind: 'system', sender_kind: 'system', content: { event: 'recall', msg_id: orig.id, actor_kind: 'user', actor_id: 17 } } as StoredMessage
    o.arrive(recall)
    await run()
    const now = async () => {
      const x = await o.store.getMessage(1, orig.id)
      return [x?.content, x?.recalled?.by]
    }
    expect(await now()).toEqual([undefined, 17])
    await (o.engine as unknown as { applyMessage(x: StoredMessage): Promise<void> }).applyMessage(orig)
    expect(await now()).toEqual([undefined, 17])
    await o.engine.putHistory([orig])
    expect(await now()).toEqual([undefined, 17])
  })

  it('手机上已经读完，积压的消息才入库：不再加未读', async () => {
    const o = setup()
    o.msgs.set(1, [m(1, 1, 100)])
    o.engine.start()
    await run()
    await o.engine.openConversation(1)
    await o.engine.closeConversation()
    slow(o.store, 1)
    for (let i = 2; i <= 40; i += 1) o.arrive(m(1, i, 100 + i))
    o.emit({ t: 'read.push', d: { conv_id: 1, self: { read_seq: 40, unread: 0, max_seq: 40 } } } as unknown as Frame)
    await run(20_000)
    const got = o.store.getConversation(1)
    await run(5)
    expect(await got).toMatchObject({ max_seq: 40, unread: 0 })
    o.arrive(m(1, 41, 200))
    await run(100)
    const next = o.store.getConversation(1)
    await run(5)
    expect(await next).toMatchObject({ max_seq: 41, unread: 1 })
  })

  it('连着发两条，第一条先得到响应：最后一条仍是第二条', async () => {
    const o = setup()
    o.msgs.set(1, [m(1, 1, 100)])
    o.engine.start()
    await run()
    await o.engine.openConversation(1)
    let answer = (): void => undefined
    o.s.hold = () => new Promise<void>((r) => (answer = r))
    await o.engine.sendMessage(1, 'text', { text: '第一条' })
    const id = await o.engine.sendMessage(1, 'text', { text: '第二条' })
    await run()
    answer()
    await run()
    expect([o.s.sent.length, await o.last(1)]).toEqual([2, id])
  })

  it('本机的钟快，等响应时别人又发了：换成服务端的时间以后，最后一条是别人那条', async () => {
    const o = setup()
    o.msgs.set(1, [m(1, 1, 100)])
    o.engine.start()
    await run()
    await o.engine.openConversation(1)
    let answer = (): void => undefined
    o.s.hold = () => new Promise<void>((r) => (answer = r))
    const id = await o.engine.sendMessage(1, 'text', { text: '我的' })
    await run()
    o.arrive(m(1, 3, 20_000))
    await run()
    answer()
    await run()
    expect((await o.store.getMessage(1, id))?.local).toBeUndefined()
    expect(await o.last(1)).toBe('c1-3')
    expect((await o.store.listMessages(1)).map((x) => x.seq)).toEqual([1, 2, 3])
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

describe('清理聊天记录缓存', () => {
  /** 一个会话 size 条；本机的清理同桌面端：没有序号的、从重新进群以前的那条起都留下。先登录、拉完最近一页。 */
  async function logged(size: number) {
    const o = setup(true)
    o.msgs.set(1, Array.from({ length: size }, (_, i) => m(1, i + 1, 100 + i)))
    const max = new Map<number, number>()
    Object.assign(o.store, {
      getLocalMaxSeq: async (id: number) => max.get(id),
      setLocalMaxSeq: async (id: number, seq: number) => void max.set(id, Math.max(seq, max.get(id) ?? 0)),
      clearSynced: async () => {
        const joined = (await o.store.getConversation(1))?.joined_seq ?? 0
        const numbered = (await o.store.listMessages(1)).filter((x) => x.seq !== undefined)
        const kept = numbered.some((x) => x.seq! <= joined)
        const gone = kept ? [] : numbered
        for (const x of gone) await o.store.removeMessage(1, x.id)
        if (!kept) max.clear()
        return gone.length
      },
    })
    o.engine.start()
    await run()
    const seqs = async () => (await o.engine.listMessages(1)).map((x) => x.seq)
    return { ...o, seqs }
  }
  const range = (from: number, to: number) => Array.from({ length: to - from + 1 }, (_, i) => from + i)

  it('清完重新对账，拉回最近一页；断线时不清', async () => {
    const { s, engine, go, seqs } = await logged(500)
    expect(await seqs()).toEqual(range(301, 500))
    expect(await engine.clearSynced()).toBe(200)
    await run()
    expect([await seqs(), s.pulls, s.syncs]).toEqual([range(301, 500), [1, 1], 3]) // 清理前后各对一次账
    // 断线时不清：对不了账
    go('reconnecting')
    s.convs = () => Promise.reject(new Error('连接已断开'))
    await expect(engine.clearSynced()).rejects.toThrow('没有清理，请再试一次')
    expect(await seqs()).toEqual(range(301, 500))
  })

  it('正在补拉时清理：那一页作废，不会和重新拉的最近一页中间缺一段', async () => {
    const { s, msgs, engine, go, seqs } = await logged(20)
    go('reconnecting')
    msgs.get(1)!.push(...Array.from({ length: 480 }, (_, i) => m(1, 21 + i, 200 + i)))
    let release!: () => void
    s.fail = () => new Promise((r) => (release = () => r(false)))
    go('online')
    await run() // 从 21 号开始的那一页还在路上
    s.fail = undefined
    await engine.clearSynced()
    release()
    await run()
    expect(await seqs()).toEqual(range(301, 500))
  })

  it('缺文件的消息清掉以后补上了文件：不单独写回来，中间不缺一段', async () => {
    const o = await logged(20)
    const { s, msgs, engine, go, arrive, seqs } = o
    arrive({ ...m(1, 21, 121, 'p2p'), kind: 'file', content: { file: { id: 0, name: '方案.zip', size: 1 } } } as StoredMessage)
    await run()
    // 正在重取时清理；之后又来了 300 条，最近一页里没有它
    go('reconnecting')
    msgs.get(1)!.push(...Array.from({ length: 300 }, (_, i) => m(1, 22 + i, 200 + i)))
    msgs.get(1)![20] = { ...m(1, 21, 121, 'p2p'), kind: 'file', content: { file: { id: 7, name: '方案.zip', size: 1 } } } as StoredMessage
    s.fail = () => new Promise((r) => setTimeout(r, 500, false))
    go('online')
    void engine.clearSynced()
    await run(3000)
    s.fail = undefined
    await run(900_000)
    expect(await seqs()).toEqual(range(122, 321))
    expect(await o.store.getMeta('files.missing')).toBeUndefined()
  })

  it('没清成：报错，作废的那一页照样补回来', async () => {
    const { store, engine, msgs, go, seqs } = await logged(20)
    go('reconnecting')
    msgs.get(1)!.push(m(1, 21, 200))
    store.clearSynced = () => Promise.reject(new Error('本地库读写失败'))
    go('online')
    await expect(engine.clearSynced()).rejects.toThrow('本地库读写失败')
    await run()
    expect(await seqs()).toEqual(range(1, 21))
  })

  it('一页写到一半时清理：后半页不再写', async () => {
    const { store, msgs, engine, go, seqs } = await logged(20)
    go('reconnecting')
    msgs.get(1)!.push(...Array.from({ length: 480 }, (_, i) => m(1, 21 + i, 200 + i)))
    const put = store.putMessage
    let cleared: Promise<unknown> | undefined
    store.putMessage = async (msg) => {
      if (msg.seq === 60) cleared ??= engine.clearSynced()
      return put(msg)
    }
    go('online')
    await run()
    await cleared
    await run()
    expect(await seqs()).toEqual(range(301, 500))
  })

  it('翻历史途中清理：取回来的那一页不写', async () => {
    const { engine, seqs } = await logged(500)
    const { seq, since } = await engine.oldestHere(1)
    expect(seq).toBe(301)
    await engine.clearSynced()
    expect(engine.stillSince(since)).toBe(false)
    await engine.putHistory(range(251, 300).map((i) => m(1, i, 99 + i)), since)
    await run()
    expect(await seqs()).toEqual(range(301, 500))
    await engine.putHistory(range(251, 300).map((i) => m(1, i, 99 + i)))
    expect(await seqs()).toEqual(range(251, 500))
  })

  it('发送中的留着：清完照常发出去，只有一条', async () => {
    const { s, engine, seqs } = await logged(30)
    let release!: () => void
    s.hold = () => new Promise((r) => (release = r))
    const id = await engine.sendMessage(1, 'text', { text: '清理时正在发' })
    await engine.clearSynced()
    expect((await engine.listMessages(1)).map((x) => [x.id, x.local?.status])).toEqual([[id, 'sending']])
    release()
    await run()
    expect([s.sent, await seqs()]).toEqual([[id], range(1, 31)])
    expect((await engine.listMessages(1)).at(-1)).toMatchObject({ id, seq: 31, local: undefined })
  })

  it('离线期间被移出又拉回：对账没成功就不清，成功后按新的 joined_seq 留下以前的', async () => {
    const { s, engine, msgs, go, seqs, snapshot } = await logged(100)
    go('reconnecting')
    msgs.set(1, [m(1, 149, 300), m(1, 150, 301)])
    let broken = true
    s.convs = () => (broken ? Promise.reject(new Error('服务器忙')) : { items: [{ ...snapshot(1), joined_seq: 148 }] })
    go('online')
    await run()
    await expect(engine.clearSynced()).rejects.toThrow('没有清理，请再试一次')
    expect(await seqs()).toEqual(range(1, 100))
    broken = false
    expect(await engine.clearSynced()).toBe(0)
    await run()
    expect(await seqs()).toEqual([...range(1, 100), 149, 150])
  })

  it('在线时被移出又拉回，重取会话没取到：按那条事件算，以前的也留下', async () => {
    const { s, store, engine, emit, seqs } = await logged(100)
    await store.putConversation({ id: 1, status: 'removed', left_seq: 100 })
    // 重取会话、对账里的会话对象都还没有：只靠事件
    s.convs = () => ({ items: [] })
    emit({ t: 'msg.push', d: { ...m(1, 101, 300), sender_kind: 'system', sender_id: 0, kind: 'system', content: { event: 'members_added', user_ids: [9] } } } as Frame)
    await run()
    expect((await store.getConversation(1))?.joined_seq).toBe(100)
    expect(await store.clearSynced!()).toBe(0)
    expect(await seqs()).toEqual(range(1, 101))
    expect(engine.myId).toBe(9)
  })

  /** 第一次读完本地最大序号之后马上清理，等清完（at 是 start 时等刚开始删）再把读到的旧序号交回去。 */
  const clearAfterRead = (o: Awaited<ReturnType<typeof logged>>, at: 'start' | 'end' = 'end') => {
    const read = o.store.getLocalMaxSeq
    let done = false
    o.store.getLocalMaxSeq = async (id) => {
      const seq = await read(id)
      if (!done) {
        done = true
        const clear = o.store.clearSynced!
        await new Promise<void>((cleared) => {
          o.store.clearSynced = () => {
            if (at === 'start') cleared()
            return clear().finally(cleared)
          }
          void o.engine.clearSynced()
        })
      }
      return seq
    }
  }

  it('推送刚读完序号就清理：不能只剩这一条', async () => {
    const o = await logged(40)
    clearAfterRead(o)
    o.arrive(m(1, 41, 300))
    await run(1_000)
    expect(await o.seqs()).toEqual(range(1, 41))
  })

  it('推送前面有缺口、刚读完序号就清理：中间不缺', async () => {
    const o = await logged(40)
    o.msgs.get(1)!.push(...Array.from({ length: 459 }, (_, i) => m(1, 41 + i, 300 + i)))
    clearAfterRead(o)
    o.arrive(m(1, 500, 900))
    await run(1_000)
    expect(await o.seqs()).toEqual(range(301, 500))
  })

  it('发送成功刚读完序号就清理：会话不会变成空白', async () => {
    const o = await logged(40)
    clearAfterRead(o)
    await o.engine.sendMessage(1, 'text', { text: '刚发的' })
    await run(1_000)
    expect(await o.seqs()).toEqual(range(1, 41))
  })

  it.each(['start', 'end'] as const)('补传后补拉刚读完序号就清理（%s）：照样拉回最近一页，不会只剩新来的', async (at) => {
    const o = await logged(500)
    o.msgs.get(1)!.push(m(1, 501, 900))
    clearAfterRead(o, at)
    await o.engine.catchUp(1)
    await run(1_000)
    expect(await o.seqs()).toEqual(range(302, 501))
  })

  it('上一次对账还在写时清理：再完整对一次，期间新来的只算一条未读', async () => {
    const { s, store, engine, arrive, snapshot, seqs } = await logged(5)
    let release!: () => void
    s.convs = async () => {
      const old = { items: [snapshot(1)] }
      s.convs = () => ({ items: [{ ...snapshot(1), read_seq: 5, unread: 1 }] })
      await new Promise<void>((r) => (release = r))
      return old
    }
    void engine.reconcile()
    await run()
    arrive(m(1, 6, 300))
    await run()
    const cleared = engine.clearSynced()
    release()
    await cleared
    await run()
    expect([await seqs(), (await store.getConversation(1))?.unread]).toEqual([range(1, 6), 1])
  })

  it('正在清理时开始往前翻：等清完再看从哪里翻', async () => {
    const { store, engine } = await logged(500)
    const clear = store.clearSynced!
    let release!: () => void
    store.clearSynced = async () => {
      await new Promise<void>((r) => (release = r))
      return clear()
    }
    const cleared = engine.clearSynced()
    await run()
    const oldest = engine.oldestHere(1)
    release()
    const { seq, since } = await oldest
    expect([seq, engine.stillSince(since)]).toEqual([undefined, true])
    await cleared
  })

  it('本机没有库（浏览器端）时没有可清的', async () => {
    const { engine } = setup()
    engine.start()
    expect(await engine.clearSynced()).toBeUndefined()
  })
})
