/** 补传时的引用：被引用的先交，编号被占用、本机没有时等一等。 */
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { encodeHlc } from '../hlc'
import type { StoredMessage } from '../store-adapter'
import { uuid7 } from '../uuid7'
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

it('等的时候又断开 40 秒：重新连上以后重新等，引用还在', async () => {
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
