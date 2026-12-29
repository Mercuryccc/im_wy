/** 补传时的引用：被引用的先交，编号被占用、本机没有时等一等。 */
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { encodeHlc } from '../hlc'
import type { StoredMessage } from '../store-adapter'
import { uuid7 } from '../uuid7'
import { WsRequestError } from '../ws'
import { encodeRaw, toStored } from './message'
import { FakeServer, Terminal } from './test-terminal'

const DIRECT = 1
const GROUP = 2
const run = (ms = 0) => vi.advanceTimersByTimeAsync(ms)
const wordsOf = (m?: StoredMessage) => (m?.content as { text?: string; file?: { name: string } } | undefined)?.text ?? (m?.content as { file?: { name: string } } | undefined)?.file?.name

/** 三台终端都在降级中；skew 是各人的时钟快多少毫秒。 */
async function office(skew: Record<number, number> = {}) {
  const server = new FakeServer([
    { id: DIRECT, type: 'direct', members: [{ id: 9 }, { id: 17 }] },
    { id: GROUP, type: 'group', members: [{ id: 9, role: 'owner' }, { id: 17 }, { id: 21 }] },
  ])
  const [wang, zhang, chen] = [9, 17, 21].map((id) => new Terminal(server, id, undefined, undefined, skew[id])) as [Terminal, Terminal, Terminal]
  for (const t of [wang, zhang, chen]) await t.login()
  await run()
  for (const t of [wang, zhang, chen]) t.down()
  return { server, wang, zhang, chen }
}

/** t 在群里直连发一条，except 那时连不上，收不到。 */
async function say(t: Terminal, text: string, quote?: string, except?: Terminal): Promise<string> {
  if (except) except.link.up = false
  const id = await t.sync.sendMessage(GROUP, 'text', { text, ...(quote ? { quote: { msg_id: quote } } : {}) })
  await run(300)
  if (except) {
    except.link.up = true
    for (const x of t.server.terminals) if (x !== except) except.link.hello(x.link)
    await run(100)
  }
  return id
}

const occupy = (server: FakeServer, id: string, convId: number, sender = 21) =>
  server.add({ conv_id: convId, id, sender_kind: 'user', sender_id: sender, kind: 'text', content: { text: '占编号的' }, hlc: encodeHlc({ millis: Date.now(), counter: 0 }), origin: 'online' })

/** 群里存档的各条引用的是哪一条。 */
function quotes(server: FakeServer): Record<string, string | undefined> {
  const list = server.list(GROUP).filter((m) => wordsOf(m) !== '占编号的' && m.kind !== 'system')
  return Object.fromEntries(list.map((m) => {
    const id = (m.content as { quote?: { msg_id: string } } | undefined)?.quote?.msg_id
    return [wordsOf(m), id && (wordsOf(server.list(GROUP).find((x) => x.id === id)) ?? '已撤回的')]
  }))
}

/** 直接写进 t 本机一条 9 发来的，待补传。 */
async function put(t: Terminal, id: string, i: number, quote?: string) {
  const signed = { v: 1 as const, id, conv_id: GROUP, sender_id: 9, device_id: 'dv_9', cert_serial: 's-dv_9', kind: 'text', content: { text: `第 ${i} 条`, ...(quote ? { quote: { msg_id: quote, sender_id: 9 } } : {}) }, hlc: encodeHlc({ millis: Date.now() - 10_000 + i, counter: 0 }) }
  const msg = toStored(signed, { raw: encodeRaw(signed)!, sig: 'x' }, { now: Date.now() })
  if (quote) (msg.content as { quote: unknown }).quote = { msg_id: quote, sender_id: 9, sender_kind: 'user', kind: 'text', summary: '' }
  await t.store.putMessage(msg)
  t.direct.resync.pending = true
}

async function again(t: Terminal, how: string): Promise<Terminal> {
  let next = t
  if (how === '重启') next = t.restart()
  else {
    t.set('connecting')
    await Promise.all([t.direct.stop(), t.sync.stop(), run(500)])
  }
  await next.login()
  return next
}

const uploads = (t: Terminal, upload: () => Promise<number>) => void ((t.direct.resync as unknown as { opts: { upload: unknown } }).opts.upload = upload)

beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(Date.UTC(2027, 0, 11, 6, 5))
  vi.spyOn(console, 'warn').mockImplementation(() => {})
})
afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
})

it('没收到被引用那条的人先恢复：等有的人来交，引用还在', async () => {
  const { server, wang, zhang, chen } = await office()
  const id = await say(wang, '周五前交付', undefined, chen)
  await say(zhang, '张同意', id)
  expect(await chen.texts(GROUP)).toEqual(['张同意'])
  chen.back()
  await run(5_000)
  expect([chen.state, quotes(server)]).toEqual(['online', {}])
  wang.back()
  await run(5_000)
  expect(quotes(server)).toEqual({ 周五前交付: undefined, 张同意: '周五前交付' })
  expect(await chen.store.listPending()).toEqual([])
})

it('没收到被引用那条的人先恢复，一直没有别人恢复：30 秒后照原样存档', async () => {
  const { server, wang, zhang, chen } = await office()
  await say(zhang, '张同意', await say(wang, '周五前交付', undefined, chen))
  chen.back()
  await run(25_000)
  expect(quotes(server)).toEqual({})
  await run(10_000)
  expect(quotes(server)).toEqual({ 张同意: undefined })
})

it.each([DIRECT, GROUP])('编号被占用的人还没恢复，又引用自己那条：别人收到了不抢着交（占在会话 %i）', async (at) => {
  const { server, wang, zhang } = await office()
  const id = await say(wang, '周五前交付')
  occupy(server, id, at)
  zhang.back()
  await run(3_000)
  await say(wang, '王补一句', id)
  await run(5_000)
  expect(quotes(server)).toEqual({})
  wang.back()
  await run(5_000)
  expect(quotes(server)).toEqual({ 周五前交付: undefined, 王补一句: '周五前交付' })
})

it.each([
  [{ 9: 3_600_000 }, 0], [{ 9: 3_600_000 }, DIRECT], [{ 9: 3_600_000 }, GROUP], [{ 9: 310_000 }, 0], [{ 17: -360_000 }, 0], [{ 17: -360_000 }, DIRECT],
])('时钟差 5 分钟以上（%o），回复的时间比被引用的早：引用还在（编号占在会话 %i）', async (skew, at) => {
  const { server, wang, zhang } = await office(skew)
  const id = await say(wang, '周五前交付')
  await say(zhang, '张同意', id)
  expect((await wang.store.listPending()).map(wordsOf)).toEqual(['张同意', '周五前交付'])
  if (at) occupy(server, id, at)
  wang.back()
  await run(2_000)
  zhang.back()
  await run(5_000)
  expect(quotes(server)).toEqual({ 周五前交付: undefined, 张同意: '周五前交付' })
})

it.each([['引用自己', [0]], ['互相引用', [1, 0]], ['三条成环', [1, 2, 0]]])('%s：都存档，不空转', async (_, to) => {
  const { server, zhang } = await office()
  const ids = to.map(() => uuid7())
  for (const [i, q] of to.entries()) await put(zhang, ids[i]!, i, ids[q])
  const read = vi.spyOn(zhang.store, 'listPending')
  zhang.back()
  await run(60_000)
  expect(server.list(GROUP)).toHaveLength(to.length)
  expect(read.mock.calls.length).toBeLessThan(40)
})

it('300 条一条引用一条：不超过 15 批，引用都在', async () => {
  const { server, zhang } = await office()
  const ids = Array.from({ length: 300 }, () => uuid7())
  for (const [i, id] of ids.entries()) await put(zhang, id, i, ids[i - 1])
  zhang.back()
  await run(5_000)
  expect(server.batches.length).toBeLessThanOrEqual(15)
  expect(Object.values(quotes(server))).toEqual([undefined, ...ids.slice(1).map((_, i) => `第 ${i} 条`)])
})

it('别人的一长串引用不占用自己回复的分批：编号被占用的照样先换好再交', async () => {
  const { server, zhang } = await office()
  const ids = Array.from({ length: 40 }, () => uuid7())
  for (const [i, id] of ids.entries()) await put(zhang, id, i, ids[i - 1])
  uploads(zhang, async () => 88)
  // 文件等别的都交完了才传，这时那一长串已经分过很多批
  await zhang.direct.sendFile(GROUP, 'file', { file: { id: 0, name: '方案.pdf', size: 1, mime: 'application/pdf', sha256: 'a'.repeat(64), path: 'c:/x' } })
  await run(300)
  const file = (await zhang.last(GROUP)).id
  await say(zhang, '见附件', file)
  occupy(server, file, DIRECT, 9)
  zhang.back()
  await run(5_000)
  expect(quotes(server)).toMatchObject({ 见附件: '方案.pdf', '第 39 条': '第 38 条' })
})

it('等的时候又收到别的直连消息：照样最多等 30 秒', async () => {
  const { server, wang, zhang } = await office()
  const id = await say(wang, '周五前交付')
  await say(zhang, '张同意', id)
  occupy(server, id, DIRECT)
  zhang.back()
  await run(2_000)
  for (let i = 0; i < 6; i++) {
    await say(wang, `接着说 ${i}`)
    await run(3_700)
  }
  expect(quotes(server)).not.toHaveProperty('张同意')
  await run(9_000)
  expect(quotes(server)).toHaveProperty('张同意', undefined)
})

it('等的时候又断开 40 秒：断着的时间不算，重新连上以后接着等，引用还在', async () => {
  const { server, wang, zhang } = await office()
  const id = await say(wang, '周五前交付')
  await say(zhang, '张同意', id)
  occupy(server, id, DIRECT)
  zhang.back()
  await run(2_000)
  zhang.down()
  await run(40_000)
  zhang.back()
  await run(3_000)
  wang.back()
  await run(5_000)
  expect(quotes(server)).toEqual({ 周五前交付: undefined, 张同意: '周五前交付' })
})

it.each([[DIRECT, '重启'], [DIRECT, '退出再登录'], [GROUP, '重启'], [GROUP, '退出再登录']])('新编号到了、回复还没交（占在会话 %i），%s：引用跟着指到新的，会话只读一遍', async (at, how) => {
  const { server, wang, zhang } = await office()
  const id = await say(wang, '周五前交付')
  for (let i = 0; i < 20; i++) await say(zhang, `回复 ${i}`, id, wang)
  occupy(server, id, at)
  zhang.back()
  await run(5_000)
  wang.back()
  while (!(await zhang.sync.listMessages(GROUP)).some((m) => m.p2p?.was === id && m.seq)) await run(10)
  expect(Object.keys(quotes(server))).toEqual(['周五前交付'])
  const next = await again(zhang, how)
  const read = vi.spyOn(next.store, 'listMessages')
  await run(5_000)
  expect(quotes(server)).toEqual({ 周五前交付: undefined, ...Object.fromEntries(Array.from({ length: 20 }, (_, i) => [`回复 ${i}`, '周五前交付'])) })
  // 其中二十来遍是每推来一条就重取会话的最后一条
  expect(read.mock.calls.length).toBeLessThan(30)
})

it('回复是文件，上传断开时新编号到了，重启以后才传上去：引用还在', async () => {
  const { server, wang, zhang } = await office()
  const id = await say(wang, '周五前交付')
  wang.link.up = false
  await zhang.direct.sendFile(GROUP, 'file', { file: { id: 0, name: '方案.pdf', size: 1, mime: 'application/pdf', sha256: 'a'.repeat(64), path: 'c:/x' }, quote: { msg_id: id } })
  await run(300)
  occupy(server, id, DIRECT)
  uploads(zhang, () => Promise.reject(new Error('断开')))
  wang.back()
  zhang.back()
  await run(60_000)
  expect(quotes(server)).toEqual({ 周五前交付: undefined })
  const next = zhang.restart()
  uploads(next, async () => 88)
  await next.login()
  await run(5_000)
  expect(quotes(server)).toEqual({ 周五前交付: undefined, '方案.pdf': '周五前交付' })
})

it.each([DIRECT, GROUP].flatMap((at) => ['王陈张', '陈王张', '王张陈', '张王陈', '张陈王', '陈张王'].map((order) => [at, order] as const)))('接连引用，占了两个编号（占在会话 %i），按 %s 先后恢复：几秒内都存档，引用都在', async (at, order) => {
  const { server, wang, zhang, chen } = await office()
  const x = await say(wang, '周五前交付')
  const z = await say(chen, '陈也同意', await say(zhang, '张同意', x))
  await say(wang, '就这么定', z)
  for (const id of [x, z]) occupy(server, id, at, 17)
  for (const name of order) {
    ;({ 王: wang, 张: zhang, 陈: chen })[name]!.back()
    await run(50)
  }
  await run(6_000)
  expect(quotes(server)).toEqual({ 周五前交付: undefined, 张同意: '周五前交付', 陈也同意: '张同意', 就这么定: '陈也同意' })
})

it('发送者撤回了另一条、两条的时间都改早过：引用不指到撤回的那条', async () => {
  const { server, wang, zhang } = await office({ 9: 300_000 })
  // 同服务端：晚于服务端时钟的改成当时的
  const add = server.add.bind(server)
  server.add = (m) => {
    const now = encodeHlc({ millis: Date.now(), counter: 0 })
    return add(m.origin === 'p2p' && BigInt(m.hlc) > BigInt(now) ? { ...m, hlc: now } : m)
  }
  const wrong = await say(wang, '发错了的一句', undefined, zhang)
  const id = await say(wang, '周五前交付')
  await say(zhang, '张同意', id, wang)
  occupy(server, id, GROUP)
  wang.back()
  await run(5_000)
  const at = new Date().toISOString()
  Object.assign(server.list(GROUP).find((m) => m.id === wrong)!, { content: undefined, recalled: { by_kind: 'user', by: 9, at } })
  server.add({ conv_id: GROUP, id: uuid7(), sender_kind: 'system', sender_id: 0, kind: 'system', origin: 'online', content: { event: 'recall', msg_id: wrong, actor_kind: 'user', actor_id: 9 }, hlc: encodeHlc({ millis: Date.now(), counter: 1 }) } as unknown as StoredMessage)
  zhang.back()
  await run(40_000)
  expect(quotes(server)).toHaveProperty('张同意')
  expect(quotes(server)['张同意']).not.toBe('已撤回的')
})

// ---- 等的同时还有别的要交 ----

/** 服务端存下 9 发的一条补传消息。 */
const archive = (server: FakeServer, id: string, text = '王的') =>
  server.add({ conv_id: GROUP, id, sender_kind: 'user', sender_id: 9, kind: 'text', content: { text }, hlc: encodeHlc({ millis: Date.now(), counter: 0 }), origin: 'p2p' })
const later = (secs: number) => new Promise<number>((resolve) => setTimeout(() => resolve(88), secs * 1000))
const sendFile = (t: Terminal, name: string) => t.direct.sendFile(GROUP, 'file', { file: { id: 0, name, size: 1, mime: 'application/pdf', sha256: uuid7().replace(/-/g, '').padEnd(64, 'a'), path: `c:/${name}` } })

/** 21 本机有 9 的一条在等（“第 0 条”，引用的那条本机没有），自己又引用它回复了“收到”。since() 是各条在恢复多少秒后存档的。 */
async function held() {
  const { server, chen } = await office()
  const id = uuid7()
  await put(chen, id, 0, uuid7())
  await say(chen, '收到', id)
  let from = Date.now()
  const start = () => {
    from = Date.now()
    chen.back()
  }
  const since = () => Object.fromEntries(server.list(GROUP).map((m) => [wordsOf(m), Math.floor((Date.parse(m.created_at!) - from) / 1000)]))
  return { server, chen, id, start, since }
}

it.each([[true, 3], [false, 30]])('自己有个文件要传 300 秒：在等的不等它传完（别人 3 秒后来交了 %s），文件只传一次', async (others, secs) => {
  const { server, chen, id, start, since } = await held()
  const upload = vi.fn(() => later(300))
  uploads(chen, upload)
  await sendFile(chen, '大文件.zip')
  await run(300)
  start()
  await run(3_000)
  if (others) archive(server, id, '第 0 条')
  await run(400_000)
  expect(since()).toEqual({ '第 0 条': secs, 收到: secs, '大文件.zip': 300 })
  expect(upload).toHaveBeenCalledTimes(1)
})

it('先后两条在等，中间传着几个文件：各自等到了就交', async () => {
  const { server, chen } = await office()
  const [first, second] = [uuid7(), uuid7()]
  await put(chen, uuid7(), 1, first)
  const secs = [3, 12, 300]
  uploads(chen, () => later(secs.shift()!))
  for (const name of ['甲', '乙', '丙']) {
    await sendFile(chen, name)
    await run(100)
  }
  const from = Date.now()
  chen.back()
  await run(5_000)
  archive(server, first)
  await run(5_000)
  await put(chen, uuid7(), 2, second)
  await run(23_000)
  archive(server, second)
  await run(2_000)
  expect(Object.values(quotes(server)).filter(Boolean)).toEqual(['王的', '王的'])
  expect(Date.now() - from).toBeLessThan(36_000)
})

it('在等一个发送者的额度：在等引用的等到了也先交', async () => {
  const { server, chen, id, start, since } = await held()
  const signed = { v: 1 as const, id: uuid7(), conv_id: GROUP, sender_id: 17, device_id: 'dv_17', cert_serial: 's-dv_17', kind: 'text', content: { text: '张的' }, hlc: encodeHlc({ millis: Date.now(), counter: 0 }) }
  await chen.store.putMessage(toStored(signed, { raw: encodeRaw(signed)!, sig: 'x' }, { now: Date.now() }))
  const handle = server.handle.bind(server)
  const until = Date.now() + 120_000
  server.handle = (u, t, d) => (t === 'sync.offline' && Date.now() < until && d.items.some((i) => i.raw === encodeRaw(signed)) ? Promise.reject(new WsRequestError('rate_limited', '', { retry_after: 120, sender_id: 17 })) : handle(u, t, d))
  start()
  await run(3_000)
  archive(server, id, '第 0 条')
  await run(130_000)
  expect(since()).toEqual({ '第 0 条': 3, 收到: 3, 张的: 120 })
})

it('在等的时候别人存档了 20 条不相干的：不跟着重跑，没传上去的文件照原来的间隔重试', async () => {
  const { server, chen, start, since } = await held()
  const from = Date.now()
  const upload = vi.fn(async () => (Date.now() - from < 40_000 ? Promise.reject(new Error('503')) : 88))
  uploads(chen, upload)
  await sendFile(chen, '方案.pdf')
  await run(300)
  const handle = vi.spyOn(server, 'handle')
  start()
  await run(1_000)
  for (let i = 0; i < 20; i++) {
    archive(server, uuid7(), `不相干的 ${i}`)
    await run(1_400)
  }
  expect(handle.mock.calls.filter(([, t]) => t === 'sync.convs').length).toBeLessThanOrEqual(4)
  await run(600_000)
  expect(since()['方案.pdf']).toBeLessThan(100)
  expect(upload.mock.calls.length).toBeLessThanOrEqual(5)
})

it('每次连上 25 秒就断：断着的时间不算，第二次连上时交', async () => {
  const { server, chen } = await held()
  for (let i = 0; i < 2; i++) {
    expect(quotes(server)).toEqual({})
    chen.back()
    await run(25_000)
    chen.down()
    await run(5_000)
  }
  expect(quotes(server)).toEqual({ '第 0 条': undefined, 收到: '第 0 条' })
})

it('正在查引用的那条时断开了：不留下已经过了的时候，重新连上后还等', async () => {
  const { server, wang, zhang } = await office()
  const id = await say(wang, '周五前交付')
  await say(zhang, '张同意', id)
  occupy(server, id, DIRECT)
  const resync = zhang.direct.resync as unknown as { checkQuote: (...a: unknown[]) => Promise<unknown> }
  const check = resync.checkQuote.bind(resync)
  const get = zhang.store.getMessage
  vi.spyOn(resync, 'checkQuote').mockImplementationOnce((...a) => {
    zhang.store.getMessage = async (...b) => {
      zhang.store.getMessage = get
      zhang.down()
      await new Promise((resolve) => setTimeout(resolve, 1))
      return get(...b)
    }
    return check(...a)
  })
  zhang.back()
  await run(40_000)
  expect(zhang.state).toBe('degraded')
  zhang.back()
  await run(3_000)
  wang.back()
  await run(5_000)
  expect(quotes(server)).toEqual({ 周五前交付: undefined, 张同意: '周五前交付' })
})

it('等到时候了、服务端一直不收：隔一阵再试，不空转', async () => {
  const { server, chen } = await office()
  await put(chen, uuid7(), 0, uuid7())
  vi.spyOn(console, 'error').mockImplementation(() => {})
  const handle = server.handle.bind(server)
  let tries = 0
  server.handle = async (u, t, d) => {
    await new Promise((resolve) => setTimeout(resolve, 20))
    if (t !== 'sync.offline') return handle(u, t, d)
    tries += 1
    throw new WsRequestError('invalid_request', '')
  }
  chen.back()
  await run(90_000)
  expect([tries >= 1, tries <= 3]).toEqual([true, true])
})

// ---- 断线发现得晚、对时、换编号，和重试的间隔 ----

/** 21 自己有一个文件要传；ok 改成 true 以前都传不上去。 */
async function failing() {
  const { server, chen } = await office()
  const state = { ok: false }
  const upload = vi.fn(async () => (state.ok ? 88 : Promise.reject(new Error('503'))))
  uploads(chen, upload)
  await sendFile(chen, '方案.pdf')
  await run(300)
  return { server, chen, state, upload, names: () => server.list(GROUP).map(wordsOf) }
}

it('断线过了 28 秒才发现：重新连上后还等一会，引用还在', async () => {
  const { server, wang, zhang } = await office()
  const id = await say(wang, '周五前交付')
  await say(zhang, '张同意', id)
  occupy(server, id, DIRECT)
  zhang.back()
  await run(2_000)
  server.answers = false
  await run(28_000)
  zhang.down()
  await run(40_000)
  server.answers = true
  zhang.back()
  await run(3_000)
  wang.back()
  await run(5_000)
  expect(quotes(server)).toEqual({ 周五前交付: undefined, 张同意: '周五前交付' })
})

it('自己等过的回复，被它引用的那条后来才到、也要等：等的时候不反复读待补传的', async () => {
  const { server, chen } = await office()
  const id = uuid7()
  await put(chen, uuid7(), 2, id)
  uploads(chen, () => later(300))
  await sendFile(chen, '大文件.zip')
  await run(300)
  const list = chen.store.listPending
  const read = vi.fn(async () => {
    await new Promise((resolve) => setTimeout(resolve, 2))
    return list()
  })
  chen.store.listPending = read
  chen.back()
  await run(8_000)
  await put(chen, id, 1, uuid7())
  await run(24_000)
  read.mockClear()
  await run(26_000)
  expect(read.mock.calls.length).toBeLessThanOrEqual(3)
  await run(5_000)
  expect(quotes(server)).toEqual({ '第 1 条': undefined, '第 2 条': '第 1 条' })
})

it.each([600, 30 * 86_400])('补传后系统时间往回拨 %i 秒：没传上去的文件照原来的间隔重试，不空转', async (secs) => {
  const { server, chen, state, upload, names } = await failing()
  const handle = vi.spyOn(server, 'handle')
  chen.back()
  await run(10_000)
  vi.setSystemTime(Date.now() - secs * 1000)
  await run(30_000)
  state.ok = true
  await run(60_000)
  expect(names()).toEqual(['方案.pdf'])
  expect(upload).toHaveBeenCalledTimes(3)
  expect(handle.mock.calls.filter(([, t]) => t === 'sync.convs').length).toBeLessThanOrEqual(3)
})

it('在等的时候系统时间往回拨 2 小时、又断开过：还是连着 30 秒就交', async () => {
  const { server, chen } = await held()
  chen.back()
  await run(5_000)
  vi.setSystemTime(Date.now() - 7_200_000)
  await run(5_000)
  chen.down()
  await run(40_000)
  chen.back()
  await run(17_000)
  expect(quotes(server)).toEqual({})
  await run(5_000)
  expect(quotes(server)).toEqual({ '第 0 条': undefined, 收到: '第 0 条' })
})

it('在等的不算已经交了：补传的进度只增不减', async () => {
  const { server, chen } = await office()
  const ids = Array.from({ length: 5 }, () => uuid7())
  for (let i = 0; i < 5; i++) await put(chen, uuid7(), i)
  for (let i = 0; i < 5; i++) await put(chen, uuid7(), 10 + i, ids[i])
  uploads(chen, () => later(60))
  await sendFile(chen, '大文件.zip')
  await run(300)
  const resync = chen.direct.resync as unknown as { progress?: { done: number }; opts: { onChange: () => void } }
  const change = resync.opts.onChange
  const seen: number[] = []
  resync.opts.onChange = () => {
    change()
    if (resync.progress) seen.push(resync.progress.done)
  }
  chen.back()
  await run(2_000)
  expect(seen.at(-1)).toBe(5)
  for (const id of ids) {
    archive(server, id)
    await run(3_000)
  }
  expect(seen.at(-1)).toBe(10)
  await run(60_000)
  expect(seen).toEqual([...seen].sort((a, b) => a - b))
})

it('正在传的文件消息编号被占用、又被叫醒：换了编号接着传，不重传', async () => {
  const { server, chen, id, start, since } = await held()
  const upload = vi.fn(() => later(300))
  uploads(chen, upload)
  const file = await sendFile(chen, '大文件.zip')
  await run(300)
  start()
  await run(2_000)
  occupy(server, file!, GROUP, 17)
  await run(1_000)
  archive(server, id, '第 0 条')
  await run(400_000)
  expect(since()).toEqual({ 占编号的: 2, '第 0 条': 3, 收到: 3, '大文件.zip': 300 })
  expect(upload).toHaveBeenCalledTimes(1)
})

it('重试隔得很久了，断开再连上：从 30 秒重新算', async () => {
  const { chen, state, names } = await failing()
  chen.back()
  await run(500_000)
  chen.down()
  await run(1_000)
  chen.back()
  await run(5_000)
  state.ok = true
  await run(27_000)
  expect(names()).toEqual(['方案.pdf'])
})

it('重试隔得很久了，后来全部交完：下一条没交成的从 30 秒重新算', async () => {
  const { server, chen, state, names } = await failing()
  chen.back()
  await run(500_000)
  state.ok = true
  await put(chen, uuid7(), 1)
  chen.direct.resync.soon()
  await run(3_000)
  expect(names()).toContain('方案.pdf')
  const handle = server.handle.bind(server)
  let refuse = true
  server.handle = async (u, t, d) => {
    if (t !== 'sync.offline' || !refuse) return handle(u, t, d)
    refuse = false
    throw new WsRequestError('invalid_request', '')
  }
  await put(chen, uuid7(), 2)
  chen.direct.resync.soon()
  await run(3_000)
  expect(names()).not.toContain('第 2 条')
  await run(30_000)
  expect(names()).toContain('第 2 条')
})

it('上一次连着时的上传晚结束：这一次在等的照样叫得醒', async () => {
  const { server, chen, id, start, since } = await held()
  const secs = [20, 300]
  uploads(chen, () => later(secs.shift()!))
  await sendFile(chen, '大文件.zip')
  await run(300)
  start()
  await run(5_000)
  chen.down()
  await run(5_000)
  chen.back()
  await run(12_000)
  archive(server, id, '第 0 条')
  await run(5_000)
  expect(since()).toEqual({ '第 0 条': 22, 收到: 22 })
})

it('还在逐条查引用的时候等到了：马上交，不等文件传完', async () => {
  const { server, chen, id, start, since } = await held()
  for (let i = 1; i <= 30; i++) await put(chen, uuid7(), i, uuid7())
  uploads(chen, () => later(300))
  await sendFile(chen, '大文件.zip')
  await run(300)
  const get = chen.store.getMessage
  chen.store.getMessage = async (...a) => {
    await new Promise((resolve) => setTimeout(resolve, 5))
    return get(...a)
  }
  start()
  await run(80)
  archive(server, id, '第 0 条')
  await run(5_000)
  expect(since()).toMatchObject({ '第 0 条': 0, 收到: 0 })
})
