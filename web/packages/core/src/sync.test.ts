import { beforeEach, describe, expect, it, vi } from 'vitest'
import { compareMessageOrder, encodeHlc, HlcClock, parseHlc, compareHlc } from './hlc'
import { uuid7, isUuid7 } from './uuid7'
import { SyncEngine } from './sync'
import { createMemorySyncStore, type StoredConversation, type StoredMessage } from './store-adapter'
import { WsRequestError } from './ws'
import type { Frame } from '@im/protocol'

// ---- HLC ----

describe('HLC', () => {
  it('编码与解析：毫秒占高 48 位，计数占低 16 位', () => {
    const v = { millis: 1799430012000, counter: 3, node: '' }
    const s = (BigInt(v.millis) << 16n) | 3n
    const parsed = parseHlc(s.toString())
    expect(parsed.millis).toBe(v.millis)
    expect(parsed.counter).toBe(3)
    expect(compareHlc(parsed, v)).toBe(0)
  })

  it('同一毫秒内递增计数，毫秒前进时计数清零', () => {
    let t = 1799430012000
    const clock = new HlcClock({ node: 'n1', now: () => t })
    const a = parseHlc(clock.now())
    const b = parseHlc(clock.now())
    expect(a.millis).toBe(b.millis)
    expect(b.counter).toBe(a.counter + 1)
    t += 5
    const c = parseHlc(clock.now())
    expect(c.millis).toBe(t)
    expect(c.counter).toBe(0)
  })

  it('recv 远端 HLC 后时钟不倒退且大于远端', () => {
    const clock = new HlcClock({ node: 'n1', now: () => 1000 })
    clock.recv('1700000000000000') // 远端未来时间
    const mine = parseHlc(clock.now())
    expect(mine.millis).toBeGreaterThanOrEqual(1700000000000000 >> 16)
  })

  it('消息按 (hlc, id) 排序', () => {
    const msgs = [
      { hlc: '100', id: 'b' },
      { hlc: '99', id: 'z' },
      { hlc: '100', id: 'a' },
    ]
    const sorted = [...msgs].sort(compareMessageOrder)
    expect(sorted.map((m) => m.id)).toEqual(['z', 'a', 'b'])
  })
})

describe('UUIDv7', () => {
  it('形状与版本位正确，时间上后生成的字典序更大', () => {
    const t = 1799430012000
    const a = uuid7(() => t)
    const b = uuid7(() => t + 1)
    expect(isUuid7(a)).toBe(true)
    expect(isUuid7(b)).toBe(true)
    expect(a < b).toBe(true)
    expect(uuid7(() => t).slice(0, 8)).toBe(a.slice(0, 8))
  })

  it('前 48 位是生成时的毫秒时间戳', () => {
    for (const t of [0, 1, 2 ** 32 - 1, 2 ** 32, 1799430012000, 2 ** 48 - 1]) {
      const hex = uuid7(() => t).replace(/-/g, '')
      expect(parseInt(hex.slice(0, 12), 16)).toBe(t)
    }
  })
})

// ---- 同步引擎 ----

interface FakeClient {
  user: { id: number }
  state: 'anonymous' | 'online' | 'reconnecting' | 'degraded'
  wsRequest: ReturnType<typeof vi.fn>
  pushListeners: Array<(f: Frame) => void>
  stateListeners: Array<(s: string) => void>
  push(frame: Frame): void
  setOnline(): void
}

function fakeClient(): FakeClient {
  const c: FakeClient = {
    user: { id: 9 },
    state: 'anonymous',
    wsRequest: vi.fn(),
    pushListeners: [],
    stateListeners: [],
    push(frame) {
      for (const cb of c.pushListeners) cb(frame)
    },
    setOnline() {
      c.state = 'online'
      for (const cb of c.stateListeners) cb('online')
    },
  }
  return c
}

type WsRoute = (t: string, d: Record<string, unknown> | undefined) => unknown

function makeEngine(route: WsRoute, options?: Partial<ConstructorParameters<typeof SyncEngine>[0]>) {
  let t = 1799430012000
  const now = () => ++t
  const fake = fakeClient()
  fake.wsRequest.mockImplementation((t: string, d: Record<string, unknown> | undefined) =>
    Promise.resolve(route(t, d ?? {})),
  )
  const client = {
    get user() {
      return fake.user
    },
    get state() {
      return fake.state
    },
    wsRequest: fake.wsRequest,
    onPush(cb: (f: Frame) => void) {
      fake.pushListeners.push(cb)
      return () => {
        const i = fake.pushListeners.indexOf(cb)
        if (i >= 0) fake.pushListeners.splice(i, 1)
      }
    },
    onStateChange(cb: (s: string) => void) {
      fake.stateListeners.push(cb)
      return () => {
        const i = fake.stateListeners.indexOf(cb)
        if (i >= 0) fake.stateListeners.splice(i, 1)
      }
    },
  } as unknown as ConstructorParameters<typeof SyncEngine>[0]['client']
  const engine = new SyncEngine({
    client,
    store: createMemorySyncStore(compareMessageOrder),
    random: () => 0,
    ...options,
    now: options?.now ?? now, // 显式放最后：防止 options 里的 undefined 覆盖默认值
  })
  return { engine, fake, now }
}

function conv(partial: Partial<StoredConversation> & { id: number }): StoredConversation {
  return { max_seq: 0, joined_seq: 0, unread: 0, ...partial }
}

function msg(partial: Partial<StoredMessage> & { conv_id: number; seq: number; id: string }): StoredMessage {
  return {
    sender_kind: 'user',
    sender_id: 17,
    kind: 'text',
    hlc: encodeHlc({ millis: 1799430012000 + partial.seq!, counter: 0 }),
    created_at: '2027-01-11T02:40:12.345Z',
    origin: 'online',
    ...partial,
  }
}

// 最后一条消息的时间：信息技术部（21:46）比张伟（16:46）新；项目周会置顶
const CONVS = [
  conv({
    id: 1101,
    type: 'group',
    name: '项目周会',
    max_seq: 12,
    read_seq: 12,
    unread: 0,
    pinned: true,
    last_msg: msg({ conv_id: 1101, seq: 12, id: '0193f2c4-044d-7000-8000-00000000000c', hlc: encodeHlc({ millis: 1799426760000, counter: 0 }) }),
  }),
  conv({
    id: 1024,
    type: 'group',
    name: '信息技术部',
    max_seq: 356,
    read_seq: 353,
    unread: 3,
    mention_seq: 340,
    last_msg: msg({ conv_id: 1024, seq: 356, id: '0193f2c4-0400-7000-8000-000000000164', hlc: encodeHlc({ millis: 1799428560000, counter: 1 }) }),
  }),
  conv({
    id: 2048,
    type: 'direct',
    peer_user: { id: 17, display_name: '张伟' },
    max_seq: 88,
    read_seq: 88,
    unread: 0,
    last_msg: msg({ conv_id: 2048, seq: 88, id: '0193f2c4-0800-7000-8000-000000000058', hlc: encodeHlc({ millis: 1799426760000, counter: 5 }) }),
  }),
]

/** 信息技术部会话（1024）可填充到 356 的路由。 */
function filledRoute(route?: WsRoute): WsRoute {
  return (t, d) => {
    if (t === 'sync.convs') return { items: [CONVS[1]] }
    if (t === 'conv.watch') return {}
    if (t === 'sync.msgs') {
      const after = (d!.after_seq as number) ?? 0
      const fill = [354, 355, 356]
        .filter((s) => s > after)
        .map((s) => msg({ conv_id: 1024, seq: s, id: `0193f2c4-0400-7000-8000-${String(s).padStart(12, '0')}` }))
      return { items: fill, has_more: false }
    }
    return route ? route(t, d) : {}
  }
}

/** 起一个引擎、上线并对账、打开 1024（拉完消息）。 */
async function startOpened(route?: WsRoute) {
  const ctx = makeEngine(filledRoute(route))
  ctx.fake.setOnline()
  ctx.engine.start()
  await ctx.engine.openConversation(1024)
  return ctx
}

beforeEach(() => {
  vi.restoreAllMocks()
})

describe('sync.convs 对账', () => {
  it('替换会话列表，置顶优先，其后按最后一条消息的时间倒序', async () => {
    const { engine, fake } = makeEngine((t) => (t === 'sync.convs' ? { items: CONVS } : {}))
    fake.setOnline()
    engine.start()
    await vi.waitFor(async () => expect((await engine.listConversations()).length).toBe(3))
    const list = await engine.listConversations()
    expect(list.map((c) => c.id)).toEqual([1101, 1024, 2048]) // 置顶的 1101 在前；1024 的最后一条比 2048 的新
    expect(await engine.getReadSeq(1024)).toBe(353)
  })

  it('会话列表按最后一条消息倒序，不按会话内序号；没有消息的排在最后', async () => {
    const { engine } = makeEngine(() => ({}))
    const older = msg({ conv_id: 1024, seq: 356, id: '0193f2c4-0400-7000-8000-000000000164', hlc: encodeHlc({ millis: 1799428560000, counter: 0 }) })
    const newer = msg({ conv_id: 2048, seq: 2, id: '0193f2c4-0800-7000-8000-000000000002', hlc: encodeHlc({ millis: 1799430012000, counter: 0 }) })
    await engine.store.putConversation(conv({ id: 1024, type: 'group', max_seq: 356, last_msg: older }))
    await engine.store.putConversation(conv({ id: 2048, type: 'direct', max_seq: 2, last_msg: newer }))
    await engine.store.putConversation(conv({ id: 3000, type: 'self', max_seq: 0 }))
    expect((await engine.listConversations()).map((c) => c.id)).toEqual([2048, 1024, 3000])
    // 1024 消息多（序号大）但最后一条是旧的；它来了新消息才回到最前面
    await engine.store.putConversation(conv({ id: 1024, type: 'group', max_seq: 357, last_msg: msg({ conv_id: 1024, seq: 357, id: '0193f2c4-0400-7000-8000-000000000165', hlc: encodeHlc({ millis: 1799430060000, counter: 0 }) }) }))
    expect((await engine.listConversations()).map((c) => c.id)).toEqual([1024, 2048, 3000])
  })
})

describe('msg.push 与缺口补齐', () => {
  it('seq == local_max+1 追加，他人消息未读 +1，本人消息不加', async () => {
    const { engine, fake } = await startOpened()
    const before = (await engine.listConversations()).find((c) => c.id === 1024)!.unread ?? 0
    const localMax = await engine.store.getLocalMaxSeq(1024)
    fake.push({ t: 'msg.push', d: msg({ conv_id: 1024, seq: (localMax ?? 0) + 1, id: uuid7(), sender_id: 21 }) })
    await vi.waitFor(async () =>
      expect(((await engine.listConversations()).find((c) => c.id === 1024)!.unread) ?? 0).toBe(before + 1),
    )
    const localMax2 = await engine.store.getLocalMaxSeq(1024)
    fake.push({ t: 'msg.push', d: msg({ conv_id: 1024, seq: (localMax2 ?? 0) + 1, id: uuid7(), sender_id: 9 }) }) // 本人（其他终端收到）
    await vi.waitFor(async () =>
      expect(((await engine.listConversations()).find((c) => c.id === 1024)!.unread) ?? 0).toBe(before + 1),
    )
  })

  it('缺口：seq 跳跃时自动补拉，提前到达的消息只入库一次', async () => {
    const { engine, fake } = makeEngine((t, d) => {
      if (t === 'sync.msgs') {
        const after = (d!.after_seq as number) ?? 0
        // 真实服务端行为：after_seq=356 时会连 357、358（含提前到达的那条）一起返回
        const seqs = [...[354, 355, 356], ...(after >= 356 ? [357, 358] : [])]
        const fill = seqs
          .filter((s) => s > after)
          .map((s) => msg({ conv_id: 1024, seq: s, id: s === 358 ? 'early' : `0193f2c4-0400-7000-8000-${String(s).padStart(12, '0')}` }))
        return { items: fill, has_more: false }
      }
      if (t === 'sync.convs') return { items: [CONVS[1]] }
      if (t === 'conv.watch') return {}
      return {}
    })
    fake.setOnline()
    engine.start()
    await engine.openConversation(1024)
    expect(await engine.store.getLocalMaxSeq(1024)).toBe(356)
    fake.push({ t: 'msg.push', d: msg({ conv_id: 1024, seq: 358, id: 'early' }) }) // 357 缺失
    await vi.waitFor(async () => expect(await engine.store.getLocalMaxSeq(1024)).toBe(358))
    expect((await engine.store.listMessages(1024)).map((m) => m.seq)).toEqual([354, 355, 356, 357, 358])
  })

  it('重复推送（seq 不大于 local_max）丢弃', async () => {
    const { engine, fake } = await startOpened()
    const localMax = (await engine.store.getLocalMaxSeq(1024))!
    fake.push({ t: 'msg.push', d: msg({ conv_id: 1024, seq: localMax - 1, id: 'dup' }) })
    await new Promise((r) => setTimeout(r, 20))
    const list = await engine.store.listMessages(1024)
    expect(list.filter((m) => m.id === 'dup').length).toBe(0)
  })

  it('未读数只加对账之后的新消息：拉到的历史、补拉和提前到达重复的都不加', async () => {
    const at = (seq: number) => msg({ conv_id: 7, seq, id: `0193f2c4-0007-7000-8000-${String(seq).padStart(12, '0')}` })
    let max = 3
    const { engine, fake } = makeEngine((t, d) => {
      if (t === 'sync.convs') return { items: [conv({ id: 7, max_seq: 3, unread: 3 })] }
      if (t !== 'sync.msgs') return {}
      const after = d!.after_seq as number
      return { items: Array.from({ length: max - after }, (_, i) => at(after + 1 + i)), has_more: false }
    })
    fake.setOnline()
    engine.start()
    await engine.reconcile()
    // 没打开过的会话来了新消息：从头补拉四条，只有第 4 条是新的
    max = 4
    fake.push({ t: 'msg.push', d: at(4) as unknown as Record<string, unknown> })
    await vi.waitFor(async () => expect(await engine.store.getLocalMaxSeq(7)).toBe(4))
    expect((await engine.listMessages(7)).length).toBe(4)
    await vi.waitFor(async () => expect((await engine.getConversation(7))?.unread).toBe(4))
    fake.push({ t: 'msg.push', d: at(5) as unknown as Record<string, unknown> })
    await vi.waitFor(async () => expect((await engine.getConversation(7))?.unread).toBe(5))
  })

  // 对方的第 4 条和写会话的动作同时到：两边错开若干个微任务，每种先后都试一遍，这条未读都不能丢
  describe('和新消息同时到时未读不少算', () => {
    const at = (seq: number) => msg({ conv_id: 7, seq, id: `0193f2c4-0007-7000-8000-${String(seq).padStart(12, '0')}` })
    const settle = () => new Promise((r) => setTimeout(r, 2))
    const GAPS = Array.from({ length: 41 }, (_, i) => i - 20)

    /** 会话 7 有 3 条、2 条未读，本地取到第 3 条；other 返回和推送同时发生的动作。返回每种先后的未读数。 */
    async function unreadOf(route: WsRoute, other: (e: ReturnType<typeof makeEngine>) => Promise<() => unknown>): Promise<number[]> {
      const got: number[] = []
      for (const gap of GAPS) {
        let first = true
        const e = makeEngine((t, d) => {
          if (t !== 'sync.convs' || !first) return route(t, d)
          first = false
          return { items: [conv({ id: 7, max_seq: 3, unread: 2 })] }
        })
        e.fake.setOnline()
        e.engine.start()
        await e.engine.reconcile()
        await e.engine.store.setLocalMaxSeq(7, 3)
        const act = await other(e)
        await settle()
        const push = () => e.fake.push({ t: 'msg.push', d: at(4) as unknown as Record<string, unknown> })
        const [a, b] = gap < 0 ? [act, push] : [push, act]
        a()
        for (let i = 0; i < Math.abs(gap); i++) await Promise.resolve()
        b()
        await settle()
        const c = (await e.engine.getConversation(7))!
        expect(c.max_seq).toBeGreaterThanOrEqual(4)
        got.push(c.unread!)
      }
      return got
    }
    const all = (n: number) => GAPS.map(() => n)

    it('自己发送成功的响应', async () => {
      let reply!: (v: unknown) => void
      const route: WsRoute = (t) => (t === 'msg.send' ? new Promise((r) => (reply = r)) : { items: [], has_more: false })
      const sent = () => reply({ seq: 5, hlc: '117942505439232100', created_at: 'x', content: { text: '甲一' } })
      const got = await unreadOf(route, async ({ engine }) => {
        await engine.sendMessage(7, 'text', { text: '甲一' })
        return sent
      })
      expect(got).toEqual(all(3))
    })

    it('对账或刷新资料的响应：服务端读出时还没有这条', async () => {
      let reply!: (v: unknown) => void
      const old = { items: [conv({ id: 7, max_seq: 3, unread: 2, name: '新群名' })] }
      const reconciled = await unreadOf((t) => (t === 'sync.convs' ? new Promise((r) => (reply = r)) : {}), async ({ engine }) => {
        void engine.reconcile()
        return () => reply(old)
      })
      expect(reconciled).toEqual(all(3))
      expect(await unreadOf(() => ({}), async ({ engine }) => () => engine.putConversation(old.items[0]!))).toEqual(all(3))
    })

    it('对账的响应已经含这条：不多算；更旧的一份晚到也不退回去', async () => {
      const got = await unreadOf(() => ({}), async ({ engine }) => () => {
        void engine.putConversation(conv({ id: 7, max_seq: 4, unread: 3, last_msg: at(4) }))
        void engine.putConversation(conv({ id: 7, max_seq: 3, unread: 2, last_msg: at(3) }))
      })
      expect(got).toEqual(all(3))
    })

    it('另一端读到第 3 条，服务端数未读时还没有第 4 条', async () => {
      const self = { read_seq: 3, unread: 0, max_seq: 3 }
      expect(await unreadOf(() => ({}), async ({ fake }) => () => fake.push({ t: 'read.push', d: { conv_id: 7, self } }))).toEqual(all(1))
    })

    it('另一端读到第 2 条，服务端数未读时已经有第 4 条：先到后到都不多算', async () => {
      const self = { read_seq: 2, unread: 2, max_seq: 4 }
      expect(await unreadOf(() => ({}), async ({ fake }) => () => fake.push({ t: 'read.push', d: { conv_id: 7, self } }))).toEqual(all(2))
      // 本机上报的响应也一样；更早的一份晚到不理
      const res = { read_seq: 3, unread: 1, max_seq: 4 }
      const act = async ({ engine, fake }: ReturnType<typeof makeEngine>) => () => {
        void engine.markReadNow(7, 3)
        fake.push({ t: 'read.push', d: { conv_id: 7, self: { read_seq: 1, unread: 3, max_seq: 4 } } })
      }
      expect(await unreadOf((t) => (t === 'read.mark' ? res : {}), act)).toEqual(all(1))
    })

    it('已读的结果已经含一条 @我 的，这条后到：未读不多加，@ 照样记', async () => {
      const self = { read_seq: 2, unread: 2, max_seq: 4 }
      for (const way of ['read.push', 'read.mark']) {
        const { engine, fake } = makeEngine((t) => (t === 'sync.convs' ? { items: [conv({ id: 7, type: 'group', max_seq: 3, unread: 2 })] } : t === 'read.mark' ? self : {}))
        fake.setOnline()
        engine.start()
        await engine.reconcile()
        await engine.store.setLocalMaxSeq(7, 3)
        if (way === 'read.push') fake.push({ t: 'read.push', d: { conv_id: 7, self } })
        else await engine.markReadNow(7, 2)
        await settle()
        fake.push({ t: 'msg.push', d: { ...at(4), content: { text: '@林晓 看一下', mentions: [9] } } as unknown as Record<string, unknown> })
        await settle()
        expect(await engine.getConversation(7)).toMatchObject({ max_seq: 4, unread: 2, mention_seq: 4 })
      }
    })

    it('另一端改了置顶、免打扰', async () => {
      const event = { kind: 'conv_settings', conv_id: 7, pinned: true, muted: false, hidden_seq: 0 }
      expect(await unreadOf(() => ({}), async ({ fake }) => () => fake.push({ t: 'event.push', d: event }))).toEqual(all(3))
    })
  })

  it('读过之后才到的旧会话资料：不把未读退回去', async () => {
    const { engine, fake } = await startOpened()
    fake.push({ t: 'read.push', d: { conv_id: 1024, self: { read_seq: 356, unread: 0, max_seq: 356 } } })
    await vi.waitFor(async () => expect(await engine.getReadSeq(1024)).toBe(356))
    await engine.putConversation(CONVS[1]!)
    expect(await engine.getConversation(1024)).toMatchObject({ read_seq: 356, unread: 0 })
  })
})

describe('已读', () => {
  it('read.mark 节流 1 秒合并上报，响应更新本地已读', async () => {
    vi.useFakeTimers()
    try {
      const marked: number[] = []
      const { engine } = makeEngine((t, d) => {
        if (t === 'read.mark') {
          marked.push((d as { read_seq: number }).read_seq)
          return { read_seq: 356, unread: 0, max_seq: 356 }
        }
        if (t === 'conv.watch') return {}
        if (t === 'sync.convs') return { items: [CONVS[1]] }
        return {}
      })
      engine.markRead(1024, 355)
      engine.markRead(1024, 356) // 节流：合并为一次
      await vi.advanceTimersByTimeAsync(1000)
      expect(marked).toEqual([356]) // 1 秒内两次合并成一次，取最大序号
      await engine.flushMark(1024)
      expect(await engine.getReadSeq(1024)).toBe(356)
    } finally {
      vi.useRealTimers()
    }
  })

  it('read.push 的 self 同步另一端的已读（未读清零）', async () => {
    const { engine, fake } = await startOpened()
    fake.push({ t: 'read.push', d: { conv_id: 1024, self: { read_seq: 356, unread: 0, max_seq: 356 } } })
    await vi.waitFor(async () => expect(await engine.getReadSeq(1024)).toBe(356))
    expect(((await engine.listConversations()).find((c) => c.id === 1024)!.unread) ?? 99).toBe(0)
  })

  it('read.push 的 members 更新成员已读表', async () => {
    const { engine, fake } = await startOpened()
    fake.push({ t: 'read.push', d: { conv_id: 1024, members: [{ user_id: 21, read_seq: 356 }] } })
    await vi.waitFor(async () => expect(await engine.listMemberReads(1024)).toContainEqual({ user_id: 21, read_seq: 356 }))
  })
})

describe('event.push', () => {
  it('AI 对话改了标题：马上换上，路上的会话对象晚到也不改回去；之后取到的照用', async () => {
    const old = conv({ id: 3120, type: 'app', title: '旧标题', max_seq: 2 })
    const { engine, fake } = makeEngine((t) => (t === 'sync.convs' ? { items: [old] } : {}))
    fake.setOnline()
    engine.start()
    await engine.reconcile()
    const since = engine.settingsMark
    fake.push({ t: 'event.push', d: { kind: 'ai_chat_updated', conv_id: 3120, title: '新标题' } })
    fake.push({ t: 'event.push', d: { kind: 'ai_chat_updated', conv_id: 99, title: '本机没有的' } })
    await engine.putConversation(old, since)
    expect((await engine.listConversations()).map((c) => [c.id, c.title])).toEqual([[3120, '新标题']])
    await engine.putConversation({ ...old, title: '更新的标题' })
    expect((await engine.getConversation(3120))?.title).toBe('更新的标题')
  })

  it('会话对象在路上时从列表移除、改了置顶：晚到的不改回去；离线期间在别处放回列表的，对账后重新出现', async () => {
    const old = conv({ id: 7, max_seq: 3, pinned: false, muted: false, last_msg: msg({ conv_id: 7, seq: 3, id: 'm3' }) })
    const set = (hidden_seq: number) => ({ t: 'event.push', d: { kind: 'conv_settings', conv_id: 7, pinned: true, muted: true, hidden_seq } })
    let during: (() => void) | undefined
    const { engine, fake } = makeEngine((t) => {
      if (t !== 'sync.convs') return {}
      during?.()
      return { items: [old] }
    })
    fake.setOnline()
    engine.start()
    await engine.reconcile()
    const shown = async () => (await engine.listConversations()).map((c) => [c.id, c.pinned, c.muted])
    during = () => fake.push(set(3))
    await engine.reconcile()
    expect([await shown(), await engine.store.getConversation(7)]).toMatchObject([[], { pinned: true, muted: true, hidden_seq: 3 }])
    // 单独取的会话对象也一样：请求发出之后又放回列表、再移除
    const since = engine.settingsMark
    fake.push(set(0))
    fake.push(set(3))
    await engine.putConversation(old, since)
    expect(await shown()).toEqual([])
    during = undefined
    await engine.reconcile()
    expect(await shown()).toEqual([[7, false, false]])
  })

  it('还没有消息的会话置顶以后仍在列表里', async () => {
    const { engine, fake } = makeEngine(() => ({}))
    engine.start()
    await engine.putConversation(conv({ id: 7, max_seq: 0 }))
    fake.push({ t: 'event.push', d: { kind: 'conv_settings', conv_id: 7, pinned: true, muted: false, hidden_seq: 0 } })
    await vi.waitFor(async () => expect((await engine.listConversations()).map((c) => [c.id, c.pinned])).toEqual([[7, true]]))
  })

  it('conv_settings 多端同步置顶/免打扰，hidden 会话从列表隐藏', async () => {
    const { engine, fake } = await startOpened()
    fake.push({ t: 'event.push', d: { kind: 'conv_settings', conv_id: 1024, pinned: true, muted: true, hidden_seq: 0 } })
    await vi.waitFor(async () => expect((await engine.getConversation(1024))?.muted).toBe(true))
    fake.push({ t: 'event.push', d: { kind: 'conv_settings', conv_id: 1024, pinned: false, muted: true, hidden_seq: 400 } })
    await vi.waitFor(async () => expect((await engine.listConversations()).some((c) => c.id === 1024)).toBe(false))
  })

  it('msg_remind：已读不弹；同一条消息 30 分钟内不重复提醒', async () => {
    const { engine, fake } = await startOpened()
    const reminds: string[] = []
    engine.onRemind((r) => reminds.push(r.msgId))
    // 先把已读推到 356：seq 356 已读 → 不弹
    fake.push({ t: 'read.push', d: { conv_id: 1024, self: { read_seq: 356, unread: 0, max_seq: 356 } } })
    await new Promise((r) => setTimeout(r, 10))
    // 已读 356 >= seq 356 → 不弹
    fake.push({ t: 'event.push', d: { kind: 'msg_remind', conv_id: 1024, msg_id: 'm0', seq: 356, sender: { id: 21, display_name: '李娜' }, summary: '看一下' } })
    await new Promise((r) => setTimeout(r, 10))
    expect(reminds.length).toBe(0)
    // seq 357 未读 → 弹一次；30 分钟内再次推送同一条不重复
    const pushRemind = () =>
      fake.push({
        t: 'event.push',
        d: { kind: 'msg_remind', conv_id: 1024, msg_id: 'm1', seq: 357, sender: { id: 21, display_name: '李娜' }, summary: '看一下' },
      })
    pushRemind()
    await new Promise((r) => setTimeout(r, 10))
    expect(reminds).toEqual(['m1'])
    pushRemind()
    await new Promise((r) => setTimeout(r, 10))
    expect(reminds.length).toBe(1)
  })

  it('retention：删除早于截止时间的本地消息', async () => {
    const { engine, fake } = await startOpened()
    expect((await engine.store.listMessages(1024)).length).toBeGreaterThan(0)
    fake.push({ t: 'event.push', d: { kind: 'retention', messages_before: '2030-01-01T00:00:00.000Z', files_before: null } })
    await vi.waitFor(async () => expect((await engine.store.listMessages(1024)).length).toBe(0))
  })

  it('retention：会话上的最后一条过期了也清掉，没过期的、正在发送的留着；对账时服务端不给最后一条也清掉', async () => {
    const old = '2024-01-01T00:00:00.000Z'
    const at = (id: number, created_at: string, more: Partial<StoredConversation> = {}) =>
      conv({ id, type: 'group', max_seq: 5, read_seq: 5, last_msg: msg({ conv_id: id, seq: 5, id: `m${id}`, created_at, content: { text: '正文' } }), ...more })
    let items = [at(1, old), at(2, '2026-12-01T00:00:00.000Z'), at(3, old), at(4, old)]
    const { engine, fake } = makeEngine((t) => (t === 'sync.convs' ? { items } : t === 'msg.send' ? new Promise(() => {}) : t === 'sync.msgs' ? { items: [], has_more: false } : {}))
    fake.setOnline()
    engine.start()
    await engine.reconcile()
    const sending = await engine.sendMessage(3, 'text', { text: '在路上' })
    const last = async (id: number) => ((await engine.getConversation(id))?.last_msg as StoredMessage | undefined)?.id
    fake.push({ t: 'event.push', d: { kind: 'retention', messages_before: '2025-01-01T00:00:00.000Z', files_before: null } })
    await vi.waitFor(async () => expect(await last(1)).toBeUndefined())
    expect([await last(2), await last(3), await last(4)]).toEqual(['m2', sending, undefined])

    // 清理时不在线，没收到 retention：对账的响应里没有最后一条
    items = [2, 3].map((id) => conv({ id, type: 'group', max_seq: 5, read_seq: 5 }))
    await engine.reconcile()
    expect([await last(2), await last(3)]).toEqual([undefined, sending])
    expect(JSON.stringify(await engine.listConversations())).not.toContain('正文')
    // 响应比本机旧：不清
    await engine.store.putConversation(at(2, old, { max_seq: 6 }))
    await engine.putConversation(conv({ id: 2, max_seq: 5 }))
    expect(await last(2)).toBe('m2')
  })

  it('还没有消息的会话：移除后不在列表里，重取资料也不回来，收到第一条消息或直连消息才出现；给它置顶不会消失', async () => {
    const empty = (id: number) => conv({ id, type: 'direct', max_seq: 0 })
    const { engine } = makeEngine(() => ({}))
    const set = { pinned: false, muted: false, hidden_seq: 0 }
    const ids = async () => (await engine.listConversations()).map((c) => c.id).sort()
    for (const id of [1, 2, 3]) await engine.putConversation(empty(id))
    engine.applyLocalConvSettings(1, { ...set, pinned: true })
    engine.applyLocalConvSettings(2, set, true)
    engine.applyLocalConvSettings(3, set, true)
    await vi.waitFor(async () => expect(await ids()).toEqual([1]))
    await engine.putConversation(empty(2))
    expect(await ids()).toEqual([1])
    await engine.putConversation({ ...empty(2), max_seq: 1 })
    expect(await ids()).toEqual([1, 2])
    await engine.insertDirect({ ...msg({ conv_id: 3, seq: 1, id: uuid7(), sender_id: 21 }), seq: undefined })
    expect(await ids()).toEqual([1, 2, 3])
  })

  it('retention：清理以后隔一会再对一次账，过期的未读和@提示跟着消掉；没有未读的、刚对过的不用', async () => {
    let items = [conv({ id: 1, type: 'group', max_seq: 5, read_seq: 0, unread: 5, mention_seq: 3 }), conv({ id: 2, type: 'group', max_seq: 5, read_seq: 0, unread: 3 })]
    const { engine, fake } = makeEngine((t) => (t === 'sync.convs' ? { items } : {}))
    fake.setOnline()
    engine.start()
    await engine.reconcile()
    vi.useFakeTimers()
    try {
      const asked = () => fake.wsRequest.mock.calls.filter(([t]) => t === 'sync.convs').length
      const before = asked()
      const prune = () => fake.push({ t: 'event.push', d: { kind: 'retention', messages_before: '2025-01-01T00:00:00.000Z', files_before: null } })
      items = [conv({ id: 1, type: 'group', max_seq: 5, read_seq: 0, unread: 0 }), conv({ id: 2, type: 'group', max_seq: 5, read_seq: 0, unread: 1 })]
      prune() // 登录成功后推的那次：刚对过账
      await vi.advanceTimersByTimeAsync(60_000)
      expect(asked()).toBe(before)
      prune()
      await vi.advanceTimersByTimeAsync(900)
      expect(asked()).toBe(before)
      await vi.advanceTimersByTimeAsync(200)
      const now = await Promise.all([1, 2].map((id) => engine.getConversation(id)))
      expect([asked(), now.map((c) => [c?.unread, c?.mention_seq])]).toEqual([before + 1, [[0, undefined], [1, undefined]]])
      items = []
      await engine.reconcile()
      const quiet = asked()
      await vi.advanceTimersByTimeAsync(60_000)
      prune()
      await vi.advanceTimersByTimeAsync(20_000)
      expect(asked()).toBe(quiet)
    } finally {
      vi.useRealTimers()
    }
  })

  it('对账：服务端不再返回的字段跟着清掉，本机自己的未读留着', async () => {
    const full = { mute_all: true, readonly_reason: 'conv_muted', notice: { text: '旧公告' }, mention_seq: 3, hidden_seq: 2, left_seq: 4, title: '旧' }
    const { engine } = makeEngine(() => ({}))
    await engine.putConversation(conv({ id: 1, type: 'group', max_seq: 5, ...full } as never))
    await engine.store.putConversation({ id: 1, unread_local: 2, mention_local: true })
    await engine.putConversation(conv({ id: 1, type: 'group', max_seq: 5 }))
    const now = (await engine.getConversation(1)) as unknown as Record<string, unknown>
    expect(Object.keys(full).filter((k) => now[k] !== undefined)).toEqual([])
    expect([now.unread_local, now.mention_local]).toEqual([2, true])
    // 响应比本机旧：它之后@本人的那条还算
    await engine.store.putConversation({ id: 1, max_seq: 7, mention_seq: 6 })
    await engine.putConversation(conv({ id: 1, type: 'group', max_seq: 5 }))
    expect((await engine.getConversation(1))?.mention_seq).toBe(6)
  })

  it('card_updated：换掉卡片内容和会话列表的摘要，不动未读；本地没有、已撤回的不理', async () => {
    const { engine, fake } = await startOpened()
    const card = (id: string, seq: number, title: string) => msg({ conv_id: 1024, seq, id, sender_kind: 'app', sender_id: 7, kind: 'card', content: { title } })
    const update = (id: string, title: string) => fake.push({ t: 'event.push', d: { kind: 'card_updated', conv_id: 1024, msg_id: id, seq: 1, content: { title }, updated_at: '2027-01-11T01:58:03.200Z' } })
    const title = async (id: string) => ((await engine.store.getMessage(1024, id))?.content as { title?: string } | undefined)?.title
    const max = (await engine.store.getLocalMaxSeq(1024))!
    fake.push({ t: 'msg.push', d: card('c1', max + 1, '告警') as unknown as Record<string, unknown> })
    await vi.waitFor(async () => expect(await title('c1')).toBe('告警'))
    const unread = (await engine.getConversation(1024))?.unread
    update('c1', '已恢复')
    update('nope', 'x')
    await vi.waitFor(async () => expect(await title('c1')).toBe('已恢复'))
    const conv = await engine.getConversation(1024)
    expect([conv?.unread, ((conv?.last_msg as StoredMessage).content as { title: string }).title]).toEqual([unread, '已恢复'])
    expect(await engine.store.getMessage(1024, 'nope')).toBeUndefined()

    // 重新取：内容旧了的换掉；没变的不再通知界面；取的同时推来更新的，以推送为准
    let notified = 0
    engine.onMessages(() => notified++)
    await engine.refreshCards(1024, () => Promise.resolve([card('c1', max + 1, '已恢复')]))
    expect(notified).toBe(0)
    await engine.refreshCards(1024, () => Promise.resolve([card('c1', max + 1, '已关闭')]))
    expect([await title('c1'), notified]).toEqual(['已关闭', 1])
    await engine.refreshCards(1024, async () => {
      update('c1', '最新')
      return [card('c1', max + 1, '旧的')]
    })
    await vi.waitFor(async () => expect(await title('c1')).toBe('最新'))
    await engine.store.putMessage({ ...card('c1', max + 1, ''), content: undefined, recalled: { by: 7, at: '' } })
    await engine.refreshCards(1024, () => Promise.resolve([card('c1', max + 1, '撤回了')]))
    expect(await title('c1')).toBeUndefined()
  })

  it('card_updated：没打开过的会话，列表里的摘要也换；不凭空多出消息，撤回了的不换', async () => {
    const { engine, fake } = await startOpened()
    const last = async () => (await engine.getConversation(1024))?.last_msg as StoredMessage
    const card = msg({ conv_id: 1024, seq: 99, id: 'c9', sender_kind: 'app', sender_id: 7, kind: 'card', content: { title: '待审批' } })
    const update = (title: string) => fake.push({ t: 'event.push', d: { kind: 'card_updated', conv_id: 1024, msg_id: 'c9', seq: 99, content: { title }, updated_at: '2027-01-11T01:58:03.200Z' } })
    await engine.store.putConversation({ id: 1024, last_msg: card })
    const unread = (await engine.getConversation(1024))?.unread
    update('已通过')
    await vi.waitFor(async () => expect((await last()).content).toEqual({ title: '已通过' }))
    expect(await engine.store.getMessage(1024, 'c9')).toBeUndefined()
    expect((await engine.getConversation(1024))?.unread).toBe(unread)
    await engine.store.putConversation({ id: 1024, last_msg: { ...card, content: undefined, recalled: { by: 7, at: '' } } })
    await engine.refreshCards(1024, () => Promise.resolve([{ ...card, content: { title: '又变了' } }]))
    expect((await last()).content).toBeUndefined()
  })

  it('会话上的最后一条不写进消息库：打开后从服务端拉完整的', async () => {
    const full = msg({ conv_id: 1024, seq: 1, id: 'long', content: { text: '字'.repeat(300) } })
    const { engine, fake } = makeEngine((t) => (t === 'sync.convs' ? { items: [{ id: 1024, type: 'group', max_seq: 1, joined_seq: 0, read_seq: 0, last_msg: { ...full, content: { text: '字'.repeat(200) } } }] } : t === 'sync.msgs' ? { items: [full], has_more: false } : {}))
    fake.setOnline()
    engine.start()
    await engine.reconcile()
    expect(await engine.listMessages(1024)).toEqual([])
    await engine.openConversation(1024)
    await vi.waitFor(async () => expect((await engine.listMessages(1024)).map((m) => m.content)).toEqual([full.content]))
  })

  it('stickers_changed：通知应用层重新取收藏表情，重复收到也只是再取一次', async () => {
    const { engine, fake } = await startOpened()
    let n = 0
    engine.onStickersChanged(() => n++)
    fake.push({ t: 'event.push', d: { kind: 'stickers_changed' } })
    fake.push({ t: 'event.push', d: { kind: 'stickers_changed' } })
    expect(n).toBe(2)
  })
})

describe('发送队列', () => {
  /** 上线的引擎；convs 是对账时服务端给的会话列表。 */
  async function onlineEngine(route: WsRoute, convs: StoredConversation[] = []) {
    const e = makeEngine((t, d) => {
      if (t === 'sync.convs') return { items: convs }
      return route(t, d)
    })
    e.fake.setOnline()
    e.engine.start()
    await e.engine.reconcile()
    return e
  }
  const seededConv: StoredConversation = { id: 1024, type: 'group', name: '测试群', max_seq: 300, joined_seq: 0, read_seq: 300 }

  it('发送成功：状态转已发送，记下服务端 seq/hlc/content，本地 HLC 推进', async () => {
    const sendRes = { seq: 357, hlc: '117942505439232100', created_at: '2027-01-11T02:15:12.345Z', content: { text: 'ok', mentions: [21] } }
    const { engine, fake } = await onlineEngine((t) => (t === 'msg.send' ? sendRes : {}), [seededConv])
    const states: Array<{ status: string }> = []
    engine.onSendState((s) => states.push({ status: s.status }))
    const id = await engine.sendMessage(1024, 'text', { text: '你好' })
    expect(id).toMatch(/^[0-9a-f-]{36}$/)
    await vi.waitFor(() => expect(states.at(-1)?.status).toBe('sent'))
    const sentFrame = fake.wsRequest.mock.calls.filter(([t]) => t === 'msg.send').at(-1)![1] as { id: string }
    expect(sentFrame.id).toBe(id)
    const stored = await engine.store.getMessage(1024, id)
    expect(stored?.seq).toBe(357)
    expect(stored?.hlc).toBe(sendRes.hlc)
    expect(stored?.content).toEqual(sendRes.content)
    expect(stored?.local).toBeUndefined()
    // 本地 HLC 被服务端 HLC 推进
    expect(compareHlc(parseHlc(engine.hlc.now()), parseHlc(sendRes.hlc))).toBeGreaterThan(0)
    // 发出这条消息的连接收不到它的 msg.push：会话的最后一条与 max_seq 在这里更新
    const conv = await engine.getConversation(1024)
    expect(conv?.max_seq).toBe(357)
    expect((conv?.last_msg as StoredMessage | undefined)?.id).toBe(id)
  })

  it('发送成功但中间有没收到的消息：先补拉，不跳过', async () => {
    const missed = msg({ conv_id: 1024, seq: 301, id: '0193f2c4-0400-7000-8000-000000000301' })
    const { engine, fake } = await onlineEngine((t, d) => {
      if (t === 'msg.send') return { seq: 302, hlc: '117942505439232100', created_at: 'x', content: (d as { content: unknown }).content }
      if (t === 'sync.msgs') return { items: d!.after_seq === 300 ? [missed] : [], has_more: false }
      return {}
    }, [seededConv])
    await engine.store.setLocalMaxSeq(1024, 300)
    const id = await engine.sendMessage(1024, 'text', { text: '你好' })
    await vi.waitFor(async () => expect((await engine.listMessages(1024)).map((m) => m.id)).toContain(missed.id))
    // 对方那条的推送晚到：不重复，未读只加一次，最后一条仍是自己发的
    fake.push({ t: 'msg.push', d: missed as unknown as Record<string, unknown> })
    await vi.waitFor(async () => expect((await engine.getConversation(1024))?.unread).toBe(1))
    expect((await engine.listMessages(1024)).length).toBe(2)
    expect(((await engine.getConversation(1024))?.last_msg as StoredMessage).id).toBe(id)
  })

  it('AI 对话里的提问没被接受：马上标失败，后面别的会话的消息照常发出；重发还用原来选的模型', async () => {
    const ai: StoredConversation = { id: 3120, type: 'app', peer_app_id: 1, title: '差旅', max_seq: 2, read_seq: 2 }
    const sent: unknown[] = []
    const { WsRequestError } = await import('./ws')
    for (const code of ['ai_quota_exceeded', 'rate_limited']) {
      sent.length = 0
      const { engine } = await onlineEngine((t, d) => {
        if (t !== 'msg.send') return {}
        sent.push([d!.conv_id, d!.model_id])
        if (d!.conv_id === 3120) throw new WsRequestError(code, '今天的 AI 额度已用完，明天 0 点恢复。', { retry_after: 60 })
        return { seq: 301, hlc: '117942505439232100', created_at: 'x', content: d!.content }
      }, [seededConv, ai])
      const id = await engine.sendMessage(3120, 'text', { text: '怎么报销' }, { model_id: '3:deepseek-chat' })
      const other = await engine.sendMessage(1024, 'text', { text: '你好' })
      await vi.waitFor(async () => expect((await engine.store.getMessage(1024, other))?.seq).toBe(301))
      expect((await engine.store.getMessage(3120, id))?.local).toMatchObject({ status: 'failed', error: '今天的 AI 额度已用完，明天 0 点恢复。' })
      engine.resend(3120, id)
      await vi.waitFor(() => expect(sent).toEqual([[3120, '3:deepseek-chat'], [1024, undefined], [3120, '3:deepseek-chat']]))
    }
  })

  it('问文件库的提问走单独的接口：响应丢了用同一个 ID 重发；没被接受马上标失败，重发还问文件库', async () => {
    const { ApiError } = await import('./rest')
    const asked: unknown[] = []
    const results: Array<() => unknown> = [
      () => { throw new TypeError('断网') },
      () => ({ seq: 3, hlc: '117942505439232100', created_at: 'x', content: { text: '怎么报销' } }),
      () => { throw new ApiError(404, 'not_found', '指定的空间不存在') },
      () => ({ seq: 4, hlc: '117942505439232200', created_at: 'x', content: { text: '再问' } }),
    ]
    const ai: StoredConversation = { id: 3120, type: 'app', peer_app_id: 1, title: '差旅', max_seq: 2, read_seq: 2 }
    const { engine, fake } = makeEngine((t) => (t === 'sync.convs' ? { items: [ai] } : {}), {
      askKb: async (m) => {
        asked.push([m.msgId, m.ask])
        return results.shift()!() as never
      },
    })
    fake.setOnline()
    engine.start()
    await engine.reconcile()
    vi.useFakeTimers()
    const ask = { kb: { space_ids: [3] } }
    const id = await engine.sendMessage(3120, 'text', { text: '怎么报销' }, ask)
    await vi.advanceTimersByTimeAsync(12_000)
    vi.useRealTimers()
    await vi.waitFor(async () => expect(await engine.store.getMessage(3120, id)).toMatchObject({ seq: 3, local: undefined }))
    expect(asked).toEqual([[id, ask], [id, ask]])
    const next = await engine.sendMessage(3120, 'text', { text: '再问' }, ask)
    await vi.waitFor(async () => expect((await engine.store.getMessage(3120, next))?.local).toMatchObject({ status: 'failed', error: '指定的空间不存在', ask }))
    engine.resend(3120, next)
    await vi.waitFor(async () => expect((await engine.store.getMessage(3120, next))?.seq).toBe(4))
    expect(asked.slice(2)).toEqual([[next, ask], [next, ask]])
    expect(fake.wsRequest.mock.calls.filter(([t]) => t === 'msg.send')).toEqual([])
  })

  it('以前收藏的大表情发不出去：写明是图片太大，别的原因照服务端说的', async () => {
    const { WsRequestError } = await import('./ws')
    const errors = [new WsRequestError('invalid_request', '参数不对', { fields: { 'content.file.id': 'too_large_dimensions' } }), new WsRequestError('invalid_request', '参数不对', { fields: { 'content.file.id': 'required' } })]
    const { engine } = await onlineEngine((t) => {
      if (t === 'msg.send') throw errors.shift()!
      return {}
    }, [seededConv])
    for (const error of ['图片太大，宽和高都不能超过 2048 像素', '参数不对']) {
      const id = await engine.sendMessage(1024, 'sticker', { file: { id: 90211 }, width: 2560, height: 1440 })
      await vi.waitFor(async () => expect((await engine.store.getMessage(1024, id))?.local).toMatchObject({ status: 'failed', error }))
    }
  })

  it('入队后会话列表立刻显示“我：…”，不等服务端确认', async () => {
    let resolveSend: (v: unknown) => void = () => {}
    const { engine } = await onlineEngine((t) => (t === 'msg.send' ? new Promise((r) => (resolveSend = r)) : {}), [seededConv])
    const id = await engine.sendMessage(1024, 'text', { text: '排队中' })
    const pending = await engine.getConversation(1024)
    expect((pending?.last_msg as StoredMessage | undefined)?.id).toBe(id)
    expect((pending?.last_msg as StoredMessage | undefined)?.local?.status).toBe('sending')
    resolveSend({ seq: 357, hlc: '117942505439232100', created_at: 'x', content: { text: '排队中' } })
  })

  it('最后一条没发出去：会话上的那一份跟着标失败，重发时改回发送中，发出后去掉；删掉失败的换回前一条', async () => {
    const { WsRequestError } = await import('./ws')
    const before = msg({ conv_id: 1024, seq: 356, id: 'before' })
    let answer: () => unknown = () => { throw new WsRequestError('muted', '群里开了全员禁言') }
    const { engine } = await onlineEngine((t) => (t === 'msg.send' ? answer() : t === 'sync.msgs' ? { items: [before], has_more: false } : {}), [{ ...seededConv, last_msg: before }])
    await engine.openConversation(1024)
    const lists = vi.fn()
    engine.onConversations(lists)
    const last = async () => {
      const m = (await engine.getConversation(1024))?.last_msg as StoredMessage
      return [m.id, m.local?.status]
    }
    const id = await engine.sendMessage(1024, 'text', { text: '在吗' })
    await vi.waitFor(async () => expect(await last()).toEqual([id, 'failed']))
    const told = lists.mock.calls.length
    let done!: (v: unknown) => void
    answer = () => new Promise((r) => (done = r))
    engine.resend(1024, id)
    await vi.waitFor(async () => expect(await last()).toEqual([id, 'sending']))
    expect(lists.mock.calls.length).toBeGreaterThan(told)
    await vi.waitFor(() => expect(done).toBeDefined())
    done({ seq: 357, hlc: '117942505439232100', created_at: 'x', content: { text: '在吗' } })
    await vi.waitFor(async () => expect(await last()).toEqual([id, undefined]))
    answer = () => { throw new WsRequestError('muted', '群里开了全员禁言') }
    const next = await engine.sendMessage(1024, 'text', { text: '再问' })
    await vi.waitFor(async () => expect(await last()).toEqual([next, 'failed']))
    await engine.dropMessage(1024, next)
    expect(await last()).toEqual([id, undefined])
  })

  describe('没发出去的是最后一条', () => {
    const at = (offset: number) => encodeHlc({ millis: 1799430012000 + offset, counter: 0 })
    const before = msg({ conv_id: 1024, seq: 356, id: 'before', hlc: at(-60_000) })
    const conv = (over: Partial<StoredConversation> = {}) => ({ ...seededConv, max_seq: 356, last_msg: before, ...over })
    const setup = (options?: Parameters<typeof makeEngine>[1]) => {
      const e = makeEngine((t, d) => {
        if (t === 'msg.send') {
          if ((d!.content as { text: string }).text === '一直没有响应') return new Promise(() => undefined)
          throw new WsRequestError('muted', '群里开了全员禁言')
        }
        return t === 'sync.convs' ? { items: [conv()] } : { items: [], has_more: false }
      }, options)
      const last = async () => {
        const m = (await e.engine.getConversation(1024))?.last_msg as StoredMessage
        return [m.id, m.local?.status]
      }
      return { ...e, last }
    }

    it('再取一次会话、重新连上：列表上仍是它，标着失败；服务端有更晚的用服务端的', async () => {
      const { engine, fake, last } = setup()
      fake.setOnline()
      engine.start()
      await engine.reconcile()
      const id = await engine.sendMessage(1024, 'text', { text: '在吗' })
      await vi.waitFor(async () => expect(await last()).toEqual([id, 'failed']))
      await engine.putConversation(conv())
      expect(await last()).toEqual([id, 'failed'])
      await engine.reconcile()
      expect(await last()).toEqual([id, 'failed'])
      await engine.putConversation(conv({ max_seq: 357, last_msg: msg({ conv_id: 1024, seq: 357, id: 'later', hlc: at(60_000) }) }))
      expect(await last()).toEqual(['later', undefined])
    })

    it.each([false, true])('断线时写的，连上以后被拒：标成失败（等着发时最后一条已经换成服务端给的：%s）', async (replaced) => {
      const { engine, fake, last } = setup()
      engine.start()
      await engine.store.putConversation(conv())
      const id = await engine.sendMessage(1024, 'text', { text: '在吗' })
      expect(await last()).toEqual([id, 'sending'])
      if (replaced) await engine.store.putConversation({ id: 1024, last_msg: before })
      fake.setOnline()
      await engine.reconcile()
      await vi.waitFor(async () => expect(await last()).toEqual([id, 'failed']))
    })

    it('带着失败的那条重新打开客户端：对账以后还在', async () => {
      const { engine, fake, last } = setup()
      const failed: StoredMessage = { ...msg({ conv_id: 1024, seq: 1, id: 'mine', hlc: at(0) }), seq: undefined, local: { status: 'failed' } }
      await engine.store.putMessage(failed)
      await engine.store.putConversation(conv({ last_msg: failed }))
      fake.setOnline()
      engine.start()
      await engine.reconcile()
      expect(await last()).toEqual(['mine', 'failed'])
    })

    it.each([true, false])('本机时钟快，发出去了但响应丢了，断线时别人又发了：重发成功后最后一条是别人的（取得到会话对象：%s）', async (fetchable) => {
      vi.useFakeTimers()
      try {
        // 服务端的时间比本机慢 60 秒
        const list: StoredMessage[] = [msg({ conv_id: 1024, seq: 1, id: 'before', hlc: at(-120_000) })]
        const add = (id: string, offset: number, over: Partial<StoredMessage> = {}) => (list.push(msg({ conv_id: 1024, seq: list.length + 1, id, hlc: at(offset - 60_000), ...over })), list.at(-1)!)
        const object = () => conv({ max_seq: list.length, read_seq: 1, last_msg: list.at(-1) })
        let lost = true
        const { engine, fake } = makeEngine(
          (t, d) => {
            if (t === 'sync.convs') return { items: [object()] }
            if (t === 'sync.msgs') return { items: list.filter((m) => m.seq! > (d!.after_seq as number)), has_more: false }
            if (t !== 'msg.send') return {}
            const known = list.find((m) => m.id === d!.id) ?? add(d!.id as string, 0, { sender_id: 9, content: d!.content })
            if (lost) throw new Error('连接已关闭')
            return known
          },
          { fetchConversation: async () => (fetchable ? object() : Promise.reject(new Error('取不到'))) },
        )
        const last = async () => {
          const m = (await engine.getConversation(1024))?.last_msg as StoredMessage
          return [m.id, m.seq, m.local]
        }
        fake.setOnline()
        engine.start()
        await engine.reconcile()
        await engine.openConversation(1024) // 本机拉到了序号 1
        const id = await engine.sendMessage(1024, 'text', { text: '我发的' })
        await vi.advanceTimersByTimeAsync(100)
        await engine.closeConversation()
        add('b', 5_000)
        await engine.reconcile()
        expect((await last())[0]).toBe(id)
        lost = false
        await vi.advanceTimersByTimeAsync(20_000)
        expect((await engine.store.getMessage(1024, id))?.seq).toBe(2)
        expect(await last()).toEqual(fetchable ? ['b', 3, undefined] : [id, 2, undefined])
        const c = add('c', 10_000)
        for (const cb of fake.pushListeners) cb({ t: 'msg.push', d: c })
        await vi.advanceTimersByTimeAsync(1_000)
        expect(await last()).toEqual(['c', 4, undefined])
        engine.stop()
      } finally {
        vi.useRealTimers()
      }
    })

    it('上一条失败时正好又发了一条：最后一条是后发的', async () => {
      const slow = createMemorySyncStore(compareMessageOrder)
      const wait = async () => {
        for (let i = 0; i < 10; i++) await undefined
      }
      const store = new Proxy(slow, {
        get: (t, key) => {
          const fn = t[key as keyof typeof t] as unknown
          return typeof fn !== 'function' ? fn : async (...args: unknown[]) => (await wait(), (fn as (...a: unknown[]) => unknown).apply(t, args))
        },
      })
      for (let gap = 0; gap < 40; gap++) {
        const { engine, fake, last } = setup({ store })
        fake.setOnline()
        engine.start()
        await engine.reconcile()
        await engine.sendMessage(1024, 'text', { text: '一' })
        for (let i = 0; i < gap; i++) await wait()
        const id = await engine.sendMessage(1024, 'text', { text: '一直没有响应' })
        for (let i = 0; i < 40; i++) await wait()
        expect([gap, ...(await last())]).toEqual([gap, id, 'sending'])
        engine.stop()
      }
    })
  })

  it('断网时排队，上线对账后按顺序重发且不重复', async () => {
    const sends: Array<{ id: string }> = []
    const { engine, fake } = makeEngine((t, d) => {
      if (t === 'sync.convs') return { items: [] }
      if (t === 'msg.send') {
        sends.push({ id: (d as { id: string }).id })
        return { seq: sends.length, hlc: '117942505439232200', created_at: 'x', content: (d as { content: unknown }).content }
      }
      return {}
    })
    engine.start() // 订阅状态：上线才冲洗队列
    const id1 = await engine.sendMessage(1024, 'text', { text: '1' })
    const id2 = await engine.sendMessage(1024, 'text', { text: '2' })
    expect(sends.length).toBe(0) // 未连接：只入队
    fake.setOnline() // 触发 reconcile → 冲洗队列
    await vi.waitFor(() => expect(sends.length).toBe(2))
    expect(sends.map((s) => s.id)).toEqual([id1, id2]) // 按序、不重复
  })

  it('永久错误（如被移出）标失败不自动重试，手动重发用同一个 id', async () => {
    let fail = true
    const sends: string[] = []
    const { engine } = await onlineEngine(async (t, d) => {
      if (t === 'msg.send') {
        sends.push((d as { id: string }).id)
        if (fail) throw new (await import('./ws')).WsRequestError('not_member', '你已被移出该群聊')
        return { seq: 1, hlc: '117942505439232200', created_at: 'x', content: (d as { content: unknown }).content }
      }
      return {}
    })
    const states: Array<{ status: string; msgId: string }> = []
    engine.onSendState((s) => states.push({ status: s.status, msgId: s.msgId }))
    const id = await engine.sendMessage(1024, 'text', { text: '你好' })
    await vi.waitFor(() => expect(states.at(-1)?.status).toBe('failed'))
    expect(sends.length).toBe(1) // 不自动重试
    const stored = await engine.store.getMessage(1024, id)
    expect(stored?.local?.status).toBe('failed')
    fail = false
    engine.resend(1024, id)
    await vi.waitFor(() => expect(states.at(-1)?.status).toBe('sent'))
    expect(sends).toEqual([id, id]) // 手动重发用同一个 id
  })

  it('rate_limited 按 retry_after 等待后自动重发', async () => {
    vi.useFakeTimers()
    try {
      let calls = 0
      const { engine } = await onlineEngine(async (t, d) => {
        if (t === 'msg.send') {
          calls += 1
          if (calls === 1) throw new (await import('./ws')).WsRequestError('rate_limited', '发送太快', { retry_after: 3 })
          return { seq: 1, hlc: '117942505439232200', created_at: 'x', content: (d as { content: unknown }).content }
        }
        return {}
      })
      const states: string[] = []
      engine.onSendState((s) => states.push(s.status))
      await engine.sendMessage(1024, 'text', { text: '你好' })
      await vi.advanceTimersByTimeAsync(100)
      expect(calls).toBe(1)
      await vi.advanceTimersByTimeAsync(3000)
      expect(calls).toBe(2) // retry_after 到点自动重发
      await vi.waitFor(() => expect(states.at(-1)).toBe('sent'))
    } finally {
      vi.useRealTimers()
    }
  })

  it('服务端返回内部错误：马上标失败、写明原因，后面的照常发；手动重发仍用同一个 ID', async () => {
    const sent: unknown[] = []
    let broken = true
    const { engine } = await onlineEngine((t, d) => {
      if (t !== 'msg.send') return {}
      sent.push([d!.conv_id, d!.id])
      if (d!.conv_id === 1024 && broken) throw new WsRequestError('internal', '服务器出错了，请稍后再试')
      return { seq: 301, hlc: '117942505439232200', created_at: 'x', content: d!.content }
    }, [seededConv, { ...seededConv, id: 2101 }])
    const id = await engine.sendMessage(1024, 'text', { text: '甲' })
    const other = await engine.sendMessage(2101, 'text', { text: '乙' })
    await vi.waitFor(async () => expect((await engine.store.getMessage(2101, other))?.seq).toBe(301))
    expect([sent, (await engine.store.getMessage(1024, id))?.local]).toMatchObject([[[1024, id], [2101, other]], { status: 'failed', error: '服务器出错了，请稍后再试' }])
    broken = false
    engine.resend(1024, id)
    await vi.waitFor(async () => expect((await engine.store.getMessage(1024, id))?.seq).toBe(301))
    expect(sent.at(-1)).toEqual([1024, id])
  })

  it('断线 5 分钟期间排的消息：从上线后第一次发出时算起，一次没有响应不标失败', async () => {
    vi.useFakeTimers()
    try {
      let calls = 0
      const { engine, fake } = await onlineEngine((t, d) => {
        if (t !== 'msg.send') return {}
        return ++calls === 1 ? new Promise(() => {}) : { seq: 301, hlc: '117942505439232200', created_at: 'x', content: d!.content }
      }, [seededConv])
      const states: string[] = []
      engine.onSendState((s) => states.push(s.status))
      fake.state = 'reconnecting'
      await engine.sendMessage(1024, 'text', { text: '断线时写的' })
      await vi.advanceTimersByTimeAsync(300_000)
      expect(calls).toBe(0)
      fake.setOnline()
      await engine.reconcile()
      await vi.advanceTimersByTimeAsync(5_100)
      expect([calls, states]).toEqual([1, []])
      await vi.advanceTimersByTimeAsync(5_000)
      expect([calls, states]).toEqual([2, ['sent']])
    } finally {
      vi.useRealTimers()
    }
  })

  it('5 秒无响应同 id 重发；超时 2 分钟标失败', async () => {
    vi.useFakeTimers()
    try {
      const sends: string[] = []
      const { engine } = await onlineEngine((t, d) => {
        if (t === 'msg.send') {
          sends.push((d as { id: string }).id)
          return new Promise(() => {}) // 永不响应
        }
        return {}
      })
      const states: string[] = []
      engine.onSendState((s) => states.push(s.status))
      await engine.sendMessage(1024, 'text', { text: '你好' })
      await vi.advanceTimersByTimeAsync(5100)
      expect(sends.length).toBe(1) // 第一次发出后 5 秒超时
      await vi.advanceTimersByTimeAsync(5000) // 5 秒后同 id 重发
      expect(sends.length).toBe(2)
      expect(sends[0]).toBe(sends[1])
      await vi.advanceTimersByTimeAsync(120_000)
      expect(states.at(-1)).toBe('failed')
    } finally {
      vi.useRealTimers()
    }
  })

  /** 服务端已经存下、响应没收到的消息。 */
  const back = (id: string) => msg({ conv_id: 1024, seq: 1, id, sender_id: 9 })
  it.each(['补拉', '历史'])('响应没收到，重启时标成了失败，%s带回来以后不再显示失败', async (how) => {
    const { engine } = await onlineEngine((t) => (t === 'sync.msgs' ? { items: [back('m1')], has_more: false } : {}), [conv({ id: 1024, max_seq: 1 })])
    await engine.store.putMessage({ ...back('m1'), seq: undefined, local: { status: 'failed' } })
    if (how === '补拉') await engine.openConversation(1024)
    else await engine.putHistory([back('m1')])
    expect(await engine.store.getMessage(1024, 'm1')).toMatchObject({ seq: 1, local: undefined })
  })

  it('一直没有响应，期间补拉带回来了：满 2 分钟不标失败', async () => {
    vi.useFakeTimers()
    try {
      let id = ''
      const { engine } = await onlineEngine((t) => (t === 'msg.send' ? new Promise(() => {}) : t === 'sync.msgs' ? { items: [back(id)], has_more: false } : {}), [conv({ id: 1024, max_seq: 1 })])
      const states: string[] = []
      engine.onSendState((s) => states.push(s.status))
      id = await engine.sendMessage(1024, 'text', { text: '你好' })
      await engine.openConversation(1024)
      expect((await engine.store.getMessage(1024, id))?.local).toBeUndefined()
      await vi.advanceTimersByTimeAsync(130_000)
      expect([states, (await engine.store.getMessage(1024, id))?.local]).toEqual([['sent'], undefined])
    } finally {
      vi.useRealTimers()
    }
  })
})

describe('撤回', () => {
  it('recallMessage 成功后本地原消息替换为撤回提示', async () => {
    const recallRes = { recalled: { by: 9, at: '2027-01-11T02:41:03.120Z' } }
    const { engine } = makeEngine((t, d) => {
      if (t === 'msg.recall') return recallRes
      if (t === 'sync.convs') return { items: [CONVS[1]] }
      if (t === 'conv.watch') return {}
      if (t === 'sync.msgs') {
        const after = (d!.after_seq as number) ?? 0
        const fill = [354, 355, 356]
          .filter((s) => s > after)
          .map((s) => msg({ conv_id: 1024, seq: s, id: `0193f2c4-0400-7000-8000-${String(s).padStart(12, '0')}` }))
        return { items: fill, has_more: false }
      }
      return {}
    })
    await engine.openConversation(1024)
    const list = await engine.store.listMessages(1024)
    const target = list.at(-1)!
    const withAi = { ...target, ai: { task_id: 't', feature: 'kb', sources: [{ snippet: '摘录' }] } as never }
    await engine.store.putMessage(withAi)
    await engine.store.putConversation({ id: 1024, last_msg: withAi })
    await engine.recallMessage(1024, target.id)
    const after = await engine.store.getMessage(1024, target.id)
    expect(after?.content).toBeUndefined()
    // 出处里有文件的摘录，和原文一起清
    expect([after?.ai, ((await engine.store.getConversation(1024))?.last_msg as StoredMessage).ai]).toEqual([undefined, undefined])
    expect(after?.recalled?.by).toBe(9)
  })

  it.each([[true], [false]])('引用它的回复也去掉摘要，会话的最后一条一起；原消息在本机：%s；引用别的不动', async (here) => {
    const { engine, fake } = await startOpened()
    const max = (await engine.store.getLocalMaxSeq(1024))!
    const reply = (n: number, id: string) => msg({ conv_id: 1024, seq: max + n, id: `r${n}`, content: { text: '收到', quote: { msg_id: id, seq: 1, sender_id: 21, summary: '测试库密码' } } as never })
    if (here) await engine.store.putMessage(msg({ conv_id: 1024, seq: 1, id: 'old', content: { text: '测试库密码' }, created_at: '2020-01-01T00:00:00.000Z' }))
    const push = (m: StoredMessage) => fake.push({ t: 'msg.push', d: m as unknown as Record<string, unknown> })
    push(reply(1, 'other'))
    push(reply(2, 'old'))
    push(msg({ conv_id: 1024, seq: max + 3, id: 'rc', hlc: '1', kind: 'system', sender_kind: 'system', sender_id: 0, content: { event: 'recall', actor_id: 21, msg_id: 'old' } }))
    await vi.waitFor(async () => expect(await engine.store.getMessage(1024, 'rc')).toBeDefined())
    await engine.store.pruneMessagesBefore?.('2021-01-01T00:00:00.000Z')
    // 撤回之前取的一页晚到，也不写回去
    await engine.putHistory([{ ...reply(2, 'old'), id: 'late', seq: 2 }])
    const quote = (m: StoredMessage | undefined) => (m?.content as { quote: unknown }).quote
    const gone = { msg_id: 'old', seq: 1, sender_id: 21, summary: '' }
    expect([quote(await engine.store.getMessage(1024, 'r2')), quote(await engine.store.getMessage(1024, 'late')), quote((await engine.getConversation(1024))?.last_msg as StoredMessage)]).toEqual([gone, gone, gone])
    expect(quote(await engine.store.getMessage(1024, 'r1'))).toMatchObject({ summary: '测试库密码' })
  })

  it('收到群管理员撤回别人的 recall 事件：原消息标记为撤回，撤回人是 actor_id', async () => {
    const { engine, fake } = await startOpened()
    const targetId = `0193f2c4-0400-7000-8000-${String(354).padStart(12, '0')}`
    fake.push({
      t: 'msg.push',
      d: msg({
        conv_id: 1024,
        seq: 357,
        id: uuid7(),
        sender_kind: 'system',
        sender_id: 0,
        kind: 'system',
        content: { event: 'recall', actor_kind: 'user', actor_id: 21, msg_id: targetId, msg_sender_id: 17 },
      }),
    })
    await vi.waitFor(async () => {
      const recalled = await engine.store.getMessage(1024, targetId)
      expect(recalled?.recalled?.by).toBe(21)
      expect(recalled?.content).toBeUndefined()
    })
  })
})

describe('未读的消息被撤回，未读数跟着减', () => {
  const settle = () => new Promise((r) => setTimeout(r, 5))
  const m = (seq: number, over: Partial<StoredMessage> = {}) => msg({ conv_id: 7, seq, id: `m${seq}`, ...over })
  const recall = (seq: number, id: string) => m(seq, { kind: 'system', sender_kind: 'system', sender_id: 0, content: { event: 'recall', actor_kind: 'user', actor_id: 17, msg_id: id, msg_sender_id: 17 } })
  /** 单聊 7 到第 2 条；here：第 2 条在不在本机，upTo：本机拉到第几条。返回推一条、看未读数、取过几次会话对象。 */
  async function chat(over: Partial<StoredConversation> = {}, here = true, upTo = over.max_seq ?? 2) {
    const gets: number[] = []
    const base = conv({ id: 7, type: 'direct', max_seq: 2, read_seq: 2, ...over })
    const e = makeEngine((t) => (t === 'sync.convs' ? { items: [base] } : t === 'sync.msgs' ? { items: [], has_more: false } : {}), {
      fetchConversation: async (id) => (gets.push(id), { ...base, max_seq: 5, unread: 1 }),
    })
    e.fake.setOnline()
    e.engine.start()
    await e.engine.reconcile()
    if (here) await e.engine.store.putMessage(m(2))
    await e.engine.store.setLocalMaxSeq(7, upTo)
    const push = async (x: StoredMessage) => {
      e.fake.push({ t: 'msg.push', d: x as unknown as Record<string, unknown> })
      await settle()
      return (await e.engine.getConversation(7))?.unread
    }
    return { push, gets, store: e.engine.store }
  }

  it('来一条撤一条，回到原来的数；同一条撤回又来一次只减一次', async () => {
    const { push, gets } = await chat()
    expect([await push(m(3)), await push(recall(4, 'm3')), await push(m(5)), await push(m(6)), await push(recall(7, 'm5')), await push(recall(7, 'm5')), await push(recall(8, 'm5'))]).toEqual([1, 0, 1, 2, 1, 1, 1])
    expect(gets).toEqual([])
  })

  it('原来就算在服务端给的未读里的也减；读过的、本人的、系统消息不减', async () => {
    const { push, store } = await chat({ read_seq: 1, unread: 1 })
    expect(await push(recall(3, 'm2'))).toBe(0)
    const more = await chat({ unread: 0 })
    expect([await more.push(m(3)), await more.push(recall(4, 'm2')), await more.push(m(5, { sender_id: 9 })), await more.push(recall(6, 'm5')), await more.push(m(7, { sender_kind: 'system', sender_id: 0, kind: 'system', content: { event: 'group_notice' } })), await more.push(recall(8, 'm7'))]).toEqual([1, 1, 1, 1, 1, 1])
    expect((await store.getMessage(7, 'm2'))?.recalled?.by).toBe(17)
  })

  it('这条撤回服务端给的未读数里已经扣过：不再减', async () => {
    const { push, gets } = await chat({ max_seq: 4, read_seq: 1, unread: 1 }, true, 3)
    expect([await push(recall(4, 'm2')), await push(m(5)), gets]).toEqual([1, 2, []])
  })

  it('本机没有原消息：有未读时重取一次会话，没有未读时不请求', async () => {
    const some = await chat({ read_seq: 0, unread: 2 }, false)
    expect([await some.push(recall(3, 'x1')), some.gets]).toEqual([1, [7]])
    const none = await chat({}, false)
    expect([await none.push(recall(3, 'x1')), none.gets]).toEqual([0, []])
  })
})

describe('没拉过消息的会话：未读的被撤回', () => {
  const settle = () => new Promise((r) => setTimeout(r, 5))
  /** 浏览器端不预先拉消息。服务端按真实规则应答：补拉给序号更大的，撤回了的只有标记没有内容，未读只算没撤回的。 */
  async function browser(messages: number, read = 0) {
    const all: StoredMessage[] = []
    const gets: number[] = []
    const add = (over: Partial<StoredMessage> = {}) => (all.push(msg({ conv_id: 7, seq: all.length + 1, id: `m${all.length + 1}`, ...over })), all.at(-1)!)
    const recall = (id: string) => {
      const at = all.findIndex((x) => x.id === id)
      all[at] = { ...all[at]!, content: undefined, recalled: { by_kind: 'user', by: 17, at: '' } }
      return add({ kind: 'system', sender_kind: 'system', sender_id: 0, content: { event: 'recall', actor_kind: 'user', actor_id: 17, msg_id: id, msg_sender_id: 17 } })
    }
    const unread = () => all.filter((x) => x.seq! > read && x.kind !== 'system' && !x.recalled).length
    const object = () => conv({ id: 7, type: 'direct', max_seq: all.length, read_seq: read, unread: unread(), last_msg: all.at(-1) })
    for (let i = 0; i < messages; i++) add()
    const e = makeEngine((t, d) => (t === 'sync.convs' ? { items: [object()] } : t === 'sync.msgs' ? { items: all.filter((x) => x.seq! > (d!.after_seq as number)).slice(0, 200), has_more: false } : {}), {
      fetchConversation: async (id) => (gets.push(id), object()),
    })
    e.fake.setOnline()
    e.engine.start()
    await e.engine.reconcile()
    /** 推一条，返回本机和服务端的未读数。 */
    const push = async (x: StoredMessage) => {
      e.fake.push({ t: 'msg.push', d: x as unknown as Record<string, unknown> })
      await settle()
      return [(await e.engine.getConversation(7))?.unread, unread()]
    }
    return { add, recall, push, gets, engine: e.engine }
  }

  it('没点开过，服务端给的未读里的一条被撤回：减 1，不用重取会话', async () => {
    const { recall, push, gets } = await browser(2)
    expect([await push(recall('m2')), gets]).toEqual([[1, 1], []])
  })

  it('断线期间来的一条，重连后被撤回：减成 0，再来一条是 1', async () => {
    const { add, recall, push, engine } = await browser(1, 1)
    add()
    await engine.reconcile()
    expect([await push(recall('m2')), await push(add())]).toEqual([[0, 0], [1, 1]])
  })

  it('来了又撤回的两条推送都丢了，由后一条补拉带回来：没有加过，也不减', async () => {
    const { add, recall, push } = await browser(1)
    add()
    recall('m2')
    expect(await push(add())).toEqual([2, 2])
  })
})

describe('翻历史、重发、换账号', () => {
  it('翻历史的请求在路上时那一页里的一条被撤回：不写入原文，标上撤回', async () => {
    const { engine, fake } = await startOpened()
    const max = (await engine.store.getLocalMaxSeq(1024))!
    const page = [msg({ conv_id: 1024, seq: 1, id: 'h1', content: { text: '撤回之前的原文' }, ai: { task_id: 't', feature: 'kb', sources: [{ snippet: '摘录' }] } as never }), msg({ conv_id: 1024, seq: 2, id: 'h2' })]
    fake.push({ t: 'msg.push', d: msg({ conv_id: 1024, seq: max + 1, id: 'rc', kind: 'system', sender_kind: 'system', sender_id: 0, content: { event: 'recall', actor_id: 21, msg_id: 'h1' } }) as unknown as Record<string, unknown> })
    await vi.waitFor(async () => expect(await engine.store.getMessage(1024, 'rc')).toBeDefined())
    await engine.putHistory(page)
    const got = await engine.store.getMessage(1024, 'h1')
    expect([got?.content, got?.ai, got?.recalled?.by, (await engine.store.getMessage(1024, 'h2'))?.recalled]).toEqual([undefined, undefined, 21, undefined])
  })

  it('翻历史取回的一页写到一半退出：写进去的和本机原有的相连', async () => {
    const { engine } = await startOpened()
    const seqs: number[] = []
    const put = engine.store.putMessage.bind(engine.store)
    engine.store.putMessage = async (m) => {
      seqs.push(m.seq!)
      await put(m)
      if (seqs.length === 2) engine.stop()
    }
    await engine.putHistory([1, 2, 3, 4].map((seq) => msg({ conv_id: 1024, seq, id: `h${seq}` })))
    expect(seqs).toEqual([4, 3])
  })

  it('AI 对话里的提问没被接受：旧版本存下的（没有 ask）重发也马上标失败，不堵住别的会话；重发能换选项', async () => {
    const sent: unknown[] = []
    const { engine, fake } = makeEngine((t, d) => {
      if (t === 'sync.convs') return { items: [conv({ id: 1, max_seq: 5 }), conv({ id: 2, type: 'app', max_seq: 5 })] }
      if (t !== 'msg.send') return { items: [], has_more: false }
      sent.push([d!.conv_id, d!.model_id])
      if (d!.conv_id === 2) throw new WsRequestError('ai_quota_exceeded', '额度已用完')
      return { seq: 6, hlc: '117942504989458435', created_at: '2027-01-11T01:58:03.200Z', content: d!.content }
    })
    fake.setOnline()
    engine.start()
    await vi.waitFor(async () => expect(await engine.listConversations()).toHaveLength(2))
    await engine.store.putMessage({ ...msg({ conv_id: 2, seq: 1, id: 'q' }), seq: undefined, local: { status: 'failed', failedAt: 1 } })
    engine.resend(2, 'q')
    await vi.waitFor(async () => expect((await engine.store.getMessage(2, 'q'))?.local).toMatchObject({ status: 'failed', error: '额度已用完' }))
    await engine.sendMessage(1, 'text', { text: '群里的' })
    await vi.waitFor(() => expect(sent).toEqual([[2, undefined], [1, undefined]]))
    engine.resend(2, 'q', { model_id: '1:a' })
    await vi.waitFor(async () => expect([sent.at(-1), (await engine.store.getMessage(2, 'q'))?.local]).toMatchObject([[2, '1:a'], { status: 'failed', ask: { model_id: '1:a' } }]))
  })

  it.each([['正等着响应', 50], ['等着重试', 1500]])('删掉第一次提问还没结果的新对话（%s）：后面排着的消息马上接着发', async (_, wait) => {
    vi.useFakeTimers()
    try {
      const sent: unknown[] = []
      const { engine, fake } = makeEngine((t, d) => {
        if (t === 'sync.convs') return { items: [conv({ id: 1, max_seq: 5 }), conv({ id: 2, type: 'app', max_seq: 0 })] }
        if (t !== 'msg.send') return { items: [], has_more: false }
        sent.push(d!.conv_id)
        return d!.conv_id === 2 ? new Promise(() => {}) : { seq: 6, hlc: '117942504989458435', created_at: '2027-01-11T01:58:03.200Z', content: d!.content }
      }, { sendTimeoutMs: 1000 })
      fake.setOnline()
      engine.start()
      await vi.advanceTimersByTimeAsync(10)
      await engine.sendMessage(2, 'text', { text: '提问' }, {})
      const id = await engine.sendMessage(1, 'text', { text: '群里的' })
      await vi.advanceTimersByTimeAsync(wait)
      expect(sent).toEqual([2])
      await engine.dropEmptyConversation(2)
      await vi.advanceTimersByTimeAsync(1000 - Math.min(wait, 1000) + 10)
      expect([sent, (await engine.store.getMessage(1, id))?.seq]).toEqual([[2, 1], 6])
    } finally {
      vi.useRealTimers()
    }
  })

  it('自己发的消息响应丢失、随后被撤回，重发成功：不写回原文，撤回标记还在', async () => {
    vi.useFakeTimers()
    try {
      let sends = 0
      const res = { seq: 6, hlc: '117942504989458435', created_at: '2027-01-11T01:58:03.200Z', content: { text: '服务端存着的原文' } }
      const { engine, fake } = makeEngine((t) => (t === 'sync.convs' ? { items: [conv({ id: 1, max_seq: 5 })] } : t === 'msg.send' ? (++sends === 1 ? new Promise(() => {}) : res) : { items: [], has_more: false }), { sendTimeoutMs: 100 })
      fake.setOnline()
      engine.start()
      await vi.advanceTimersByTimeAsync(10)
      const id = await engine.sendMessage(1, 'text', { text: '原文' })
      fake.push({ t: 'msg.push', d: msg({ conv_id: 1, seq: 7, id: 'rc', kind: 'system', sender_kind: 'system', sender_id: 0, content: { event: 'recall', actor_id: 21, msg_id: id } }) as unknown as Record<string, unknown> })
      await vi.advanceTimersByTimeAsync(6000)
      const got = await engine.store.getMessage(1, id)
      expect([sends, got?.seq, got?.content, got?.recalled?.by, got?.local]).toEqual([2, 6, undefined, 21, undefined])
      expect(JSON.stringify([await engine.listConversations(), await engine.listMessages(1)])).not.toContain('原文')
    } finally {
      vi.useRealTimers()
    }
  })

  it('取会话对象的途中换了账号：前一个账号的未读和已读位置不写进来', async () => {
    let give = (_: StoredConversation): void => undefined
    const mine = conv({ id: 5, type: 'group', max_seq: 9, read_seq: 2, unread: 4 })
    let items: StoredConversation[] = []
    const { engine, fake } = makeEngine((t) => (t === 'sync.convs' ? { items } : { items: [], has_more: false }), { fetchConversation: () => new Promise((r) => (give = r)) })
    fake.setOnline()
    engine.start()
    await engine.reconcile()
    fake.push({ t: 'msg.push', d: msg({ conv_id: 5, seq: 9, id: 'x' }) as unknown as Record<string, unknown> })
    await new Promise((r) => setTimeout(r, 5))
    engine.stop()
    give({ ...mine, read_seq: 8, unread: 1 })
    await new Promise((r) => setTimeout(r, 5))
    expect(await engine.store.getConversation(5)).toBeUndefined()
    items = [mine]
    fake.user = { id: 21 }
    engine.start()
    await engine.reconcile()
    const got = await engine.getConversation(5)
    expect([got?.unread, got?.read_seq]).toEqual([4, 2])
  })
})

describe('内存存储', () => {
  it('乱序写入、同一条重写改了时间，取出来仍按 (hlc, id) 排序且不重复', async () => {
    const store = createMemorySyncStore(compareMessageOrder)
    const put = (id: string, ms: number) => store.putMessage({ conv_id: 1, id, kind: 'text', hlc: (BigInt(ms) << 16n).toString() })
    for (const [id, ms] of [['c', 3], ['a', 1], ['e', 5], ['b2', 2], ['b1', 2], ['d', 4]] as const) await put(id, ms)
    expect((await store.listMessages(1)).map((m) => m.id)).toEqual(['a', 'b1', 'b2', 'c', 'd', 'e'])
    await put('a', 9)
    await put('c', 3)
    expect((await store.listMessages(1)).map((m) => m.id)).toEqual(['b1', 'b2', 'c', 'd', 'e', 'a'])
  })
})

describe('stop', () => {
  it('登出后退订推送、清空本地状态，之后到达的推送不再入库；换账号重新 start 按新用户对账', async () => {
    const ctx = makeEngine(filledRoute())
    ctx.fake.setOnline()
    ctx.engine.start()
    await ctx.engine.openConversation(1024)
    expect((await ctx.engine.listConversations()).length).toBe(1)
    ctx.engine.stop()
    expect(await ctx.engine.listConversations()).toHaveLength(0)
    expect(ctx.fake.pushListeners).toHaveLength(0)
    expect(ctx.fake.stateListeners).toHaveLength(0)
    ctx.fake.push({ t: 'msg.push', d: msg({ conv_id: 1024, seq: 357, id: uuid7(), sender_id: 21 }) })
    await new Promise((r) => setTimeout(r, 20))
    expect(await ctx.engine.store.getConversation(1024)).toBeUndefined()
    // 换账号重新登录：只订阅一次，对账后列表恢复
    ctx.fake.user = { id: 21 }
    ctx.engine.start()
    ctx.engine.start()
    expect(ctx.fake.pushListeners).toHaveLength(1)
    await ctx.engine.reconcile()
    expect((await ctx.engine.listConversations()).length).toBe(1)
  })

  it('存储有 close（桌面端本地库）时登出只关库，不清空', async () => {
    const base = createMemorySyncStore(compareMessageOrder)
    const clear = vi.spyOn(base, 'clear')
    const close = vi.fn(async () => {})
    const ctx = makeEngine(filledRoute(), { store: { ...base, close } })
    ctx.fake.setOnline()
    ctx.engine.start()
    await ctx.engine.openConversation(1024)
    ctx.engine.stop()
    expect(close).toHaveBeenCalledTimes(1)
    expect(clear).not.toHaveBeenCalled()
    expect(await base.listConversations()).toHaveLength(1)
  })
})
