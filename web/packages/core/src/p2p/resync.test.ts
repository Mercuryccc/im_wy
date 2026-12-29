import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { encodeHlc } from '../hlc'
import type { StoredMessage } from '../store-adapter'
import { uuid7 } from '../uuid7'
import { WsRequestError } from '../ws'
import { decodeRaw, toStored } from './message'
import { FakeServer, Terminal } from './test-terminal'

const DIRECT = 1
const GROUP = 2
const run = (ms = 0) => vi.advanceTimersByTimeAsync(ms)
const text = (t: string) => ({ text: t })
const NOW = Date.UTC(2027, 0, 11, 6, 5)

async function office(skew: Record<number, number> = {}) {
  const server = new FakeServer([
    { id: DIRECT, type: 'direct', members: [{ id: 9 }, { id: 17 }] },
    { id: GROUP, type: 'group', members: [{ id: 9, role: 'owner' }, { id: 17 }, { id: 21 }] },
  ])
  const pc = (id: number) => new Terminal(server, id, undefined, undefined, skew[id])
  const [wang, zhang, chen] = [pc(9), pc(17), pc(21)]
  const all = [wang, zhang, chen]
  for (const t of all) await t.login()
  await run()
  return { server, wang, zhang, chen, all }
}

/** 从现在起，服务端的响应晚 net 毫秒，本机库读写各晚 db 毫秒；返回的函数恢复原样。 */
function slow(server: FakeServer, t: Terminal, net: number, db: number): () => void {
  const wait = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms))
  const handle = server.handle.bind(server)
  const store = { ...t.store }
  server.handle = async (u, name, d) => (await wait(net), handle(u, name, d))
  for (const [k, fn] of Object.entries(t.store)) if (typeof fn === 'function') Object.assign(t.store, { [k]: async (...a: unknown[]) => (await wait(db), (fn as (...x: unknown[]) => unknown)(...a)) })
  return () => void Object.assign(t.store, store)
}

beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(NOW)
})
afterEach(() => vi.useRealTimers())

describe('恢复后的补传', () => {
  it('两端都补传同一批消息：服务端和两边本地都只留一份，顺序是发出时的顺序', async () => {
    const { server, all, wang, zhang, chen } = await office()
    await wang.sync.sendMessage(GROUP, 'text', text('在线的'))
    await run(100)
    chen.link.up = false
    for (const t of all) t.down()
    for (const [t, words] of [[wang, '一'], [zhang, '二'], [wang, '三']] as const) {
      await t.sync.sendMessage(GROUP, 'text', text(words))
      await run(1_000)
    }
    const states: string[] = []
    wang.client.onStateChange((s) => states.push(s))
    for (const t of all) t.back()
    expect(wang.state).toBe('resyncing')
    expect(chen.state).toBe('online') // 没有要补传的，直接回到在线
    await run(2_000)
    expect(states).toEqual(['resyncing', 'online'])
    expect(server.list(GROUP)).toHaveLength(4)
    for (const t of all) {
      expect(await t.texts(GROUP)).toEqual(['在线的', '一', '二', '三'])
      expect(await t.store.listPending()).toEqual([])
      expect((await t.sync.listMessages(GROUP)).every((m) => m.seq !== undefined && !m.p2p?.raw)).toBe(true)
    }
    // 没连上直连的人恢复后也收到了，未读数对
    expect((await chen.badge(GROUP))[0]).toBe(4)
    expect(((await chen.sync.getConversation(GROUP))?.last_msg as { content: unknown }).content).toEqual(text('三'))
  })

  it('发送者一直没上线：由收到的人替他补传，发送者是原来的人', async () => {
    const { server, all, wang, zhang, chen } = await office()
    for (const t of all) t.down()
    await wang.sync.sendMessage(GROUP, 'text', text('我先走了'))
    await run(300)
    zhang.back()
    await run(1_000)
    expect(server.list(GROUP)).toMatchObject([{ sender_id: 9, origin: 'p2p', content: text('我先走了') }])
    chen.back()
    await run(1_000)
    expect(server.list(GROUP)).toHaveLength(1)
    expect(await chen.texts(GROUP)).toEqual(['我先走了'])
  })

  it('会话里只有一条、已经过了保留期：删掉以后列表和本地库里都没有原文，重连、重启也没有', async () => {
    const { server, all, wang, zhang } = await office()
    for (const t of all) t.down()
    await wang.sync.sendMessage(DIRECT, 'text', text('早就过期的原文'))
    await run(300)
    server.judge = () => ({ reason: 'retention_expired' })
    const clean = async (t: Terminal) => {
      expect(await t.texts(DIRECT)).toEqual([])
      expect(JSON.stringify((await t.sync.getConversation(DIRECT)) ?? {})).not.toContain('原文')
    }
    for (const t of [wang, zhang]) {
      t.back()
      await run(3_000)
      await clean(t)
      t.down()
      t.back()
      await run(3_000)
      await clean(t)
    }
    const again = wang.restart()
    await again.login()
    await run(3_000)
    await clean(again)
  })

  it('恢复时补拉到更早的消息：会话的最后一条不退回去', async () => {
    const { wang, zhang, chen } = await office()
    wang.down()
    zhang.down()
    await chen.sync.sendMessage(GROUP, 'text', text('先发的'))
    await run(1_000)
    await wang.sync.sendMessage(GROUP, 'text', text('后发的'))
    await run(300)
    const last: unknown[] = []
    wang.sync.onConversations(async () => {
      last.push(((await wang.sync.getConversation(GROUP))?.last_msg as { content: unknown }).content)
    })
    wang.back()
    await run(2_000)
    expect(await wang.texts(GROUP)).toEqual(['先发的', '后发的'])
    expect(last.length).toBeGreaterThan(0)
    for (const content of last) expect(content).toEqual(text('后发的'))
  })

  it('补传中又断开：进度作废，下次上线接着传，不重复', async () => {
    const { server, all, wang } = await office()
    for (const t of all) t.link.up = false
    for (const t of all) t.down()
    for (let i = 0; i < 230; i++) await wang.sync.sendMessage(DIRECT, 'text', text(`第${i}条`))
    const handle = server.handle.bind(server)
    let offline = 0
    server.handle = (u, t, d) => {
      if (t === 'sync.offline' && ++offline === 2) {
        handle(u, t, d) // 服务端已入库，响应没送到
        queueMicrotask(() => wang.down())
        return new Promise(() => undefined)
      }
      return handle(u, t, d)
    }
    wang.back()
    await run(100)
    expect(wang.state).toBe('degraded')
    expect(wang.direct.resync.progress).toBeUndefined()
    expect(server.list(DIRECT)).toHaveLength(200)
    wang.back()
    await run(1_000)
    expect(wang.state).toBe('online')
    expect(server.list(DIRECT)).toHaveLength(230)
    expect(await wang.texts(DIRECT)).toEqual(Array.from({ length: 230 }, (_, i) => `第${i}条`))
    expect(await wang.store.listPending()).toEqual([])
    // 第二次上线先补拉：已入库的 100 条不用再传
    expect(server.batches).toEqual([100, 100, 30])
  })

  it('每批不超过 900 KB', async () => {
    const { server, all, wang } = await office()
    for (const t of all) t.link.up = false
    for (const t of all) t.down()
    for (let i = 0; i < 90; i++) await wang.sync.sendMessage(DIRECT, 'text', text('字'.repeat(5000)))
    wang.back()
    await run(1_000)
    expect(server.batches.reduce((a, b) => a + b)).toBe(90)
    expect(Math.max(...server.batches) * 5000 * 4).toBeLessThan(900 * 1024)
  })

  it('被拒绝：过了保留期的从本地删掉，其他原因的留着并记下原因，不再重试', async () => {
    const { server, all, wang, zhang } = await office()
    zhang.link.up = false
    for (const t of all) t.down()
    const ok = await wang.sync.sendMessage(DIRECT, 'text', text('正常'))
    const bad = await wang.sync.sendMessage(DIRECT, 'text', text('不让存'))
    const old = await wang.sync.sendMessage(DIRECT, 'text', text('太早'))
    server.judge = (_, id) => (id === bad ? { reason: 'not_member' } : id === old ? { reason: 'retention_expired' } : undefined)
    wang.back()
    await run(1_000)
    expect((await wang.sync.listMessages(DIRECT)).map((m) => [m.id, m.p2p?.state, m.p2p?.reason])).toEqual([
      [ok, 'archived', undefined],
      [bad, 'rejected', 'not_member'],
    ])
    expect((await wang.sync.getConversation(DIRECT))?.last_msg).not.toMatchObject({ id: old })
    expect(wang.direct.resync.pending).toBe(false)
    expect(server.batches).toEqual([3])
    // 自己发的留着原文
    expect((await wang.store.getMessage(DIRECT, bad))?.p2p?.raw).toBeTruthy()
  })

  it('别人发来的被拒绝：清掉原文和签名，内容还在', async () => {
    const { server, all, wang, zhang } = await office()
    for (const t of all) t.down()
    await wang.sync.sendMessage(DIRECT, 'text', text('不让存'))
    await run(300)
    server.judge = () => ({ reason: 'cert_unknown' })
    zhang.back()
    await run(1_000)
    expect(await zhang.sync.listMessages(DIRECT)).toMatchObject([{ content: text('不让存'), p2p: { state: 'rejected', reason: 'cert_unknown', raw: undefined, sig: undefined } }])
  })

  it('限流 1 秒后重发，出错 5 秒后重发；服务端说这台终端不能补传就结束，消息留着', async () => {
    const { server, all, wang } = await office()
    vi.spyOn(console, 'error').mockImplementation(() => undefined)
    for (const t of all) t.down()
    await wang.sync.sendMessage(DIRECT, 'text', text('等等'))
    await run(300)
    const handle = server.handle.bind(server)
    const errors = ['rate_limited', 'internal']
    server.handle = (u, t, d) => {
      const code = t === 'sync.offline' ? errors.shift() : undefined
      return code ? Promise.reject(new WsRequestError(code, code)) : handle(u, t, d)
    }
    wang.back()
    await run(5_900)
    expect([wang.state, server.list(DIRECT).length]).toEqual(['resyncing', 0])
    await run(200)
    expect([wang.state, server.list(DIRECT).length]).toEqual(['online', 1])

    wang.down()
    await wang.sync.sendMessage(DIRECT, 'text', text('再等等'))
    errors.push('p2p_not_allowed')
    wang.back()
    await run(100)
    expect([wang.state, (await wang.store.listPending()).length]).toEqual(['online', 1])
  })

  it('消息很多、反复被限流：按 retry_after 等，不算失败，一次补传就全部存档', async () => {
    const { server, all, wang } = await office()
    all[1]!.link.up = false
    for (const t of all) t.down()
    for (let i = 0; i < 1000; i++) await wang.sync.sendMessage(DIRECT, 'text', text(`第 ${i} 条`))
    const handle = server.handle.bind(server)
    let refused = 0
    let until = 0
    server.handle = (u, t, d) => {
      if (t !== 'sync.offline') return handle(u, t, d)
      if (Date.now() < until) throw new Error('没有等够就重发了')
      // 每一批都先被限一次
      if (refused <= server.batches.length) {
        refused += 1
        until = Date.now() + 4_000
        return Promise.reject(new WsRequestError('rate_limited', '', { retry_after: 4 }))
      }
      return handle(u, t, d)
    }
    const failed = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    wang.back()
    await run(39_000)
    expect(wang.state).toBe('resyncing')
    await run(3_000)
    expect([wang.state, server.list(DIRECT).length, refused, failed.mock.calls]).toEqual(['online', 1000, 10, []])
    expect(await wang.store.listPending()).toEqual([])
  })

  it('同一批连着被限流很多次：一直等到能交为止', async () => {
    const { server, all, wang } = await office()
    for (const t of all) t.down()
    await wang.sync.sendMessage(DIRECT, 'text', text('等等'))
    const handle = server.handle.bind(server)
    let left = 8
    server.handle = (u, t, d) => (t === 'sync.offline' && left-- > 0 ? Promise.reject(new WsRequestError('rate_limited', '', { retry_after: 2 })) : handle(u, t, d))
    wang.back()
    await run(15_900)
    expect(wang.state).toBe('resyncing')
    await run(300)
    expect([wang.state, server.list(DIRECT).length]).toEqual(['online', 1])
  })

  it('有个发送者的额度用完：别人的（含带文件的）照样存档；引用了他的等他的先存；额度恢复后全部存完，引用还在', async () => {
    const { server, all, wang, zhang, chen } = await office()
    for (const t of all) t.down()
    const quoted = await zhang.sync.sendMessage(GROUP, 'text', text('张一'))
    await run(100)
    for (const words of ['张二', '张三']) await zhang.sync.sendMessage(GROUP, 'text', text(words))
    await run(100)
    for (let i = 0; i < 20; i++) await wang.sync.sendMessage(DIRECT, 'text', text(`我的 ${i}`))
    await wang.sync.sendMessage(DIRECT, 'file', { file: { id: 0, name: '现场照片.zip', size: 10, mime: 'application/zip', sha256: 'c0'.repeat(32), path: 'C:\\x.zip' } })
    ;(wang.direct.resync as unknown as { opts: { upload: unknown } }).opts.upload = async () => 88
    await wang.sync.sendMessage(GROUP, 'text', { ...text('引用'), quote: { msg_id: quoted, sender_id: 17, kind: 'text', summary: '张一' } })
    await chen.sync.sendMessage(GROUP, 'text', text('陈一'))
    await run(300)
    // 张的额度被他自己占着：到 until 才放开。同真实服务端：排在前面的已经入库，到他那条整帧返回
    const until = Date.now() + 60_000
    const handle = server.handle.bind(server)
    let refused = 0
    server.handle = (u, t, d) => {
      if (t !== 'sync.offline') return handle(u, t, d)
      const at = d.items.findIndex((x) => decodeRaw(x.raw)?.sender_id === 17)
      if (at < 0 || Date.now() >= until) return handle(u, t, d)
      refused += 1
      if (at) handle(u, t, { ...d, items: d.items.slice(0, at) })
      return Promise.reject(new WsRequestError('rate_limited', '', { retry_after: 5, sender_id: 17 }))
    }
    wang.back()
    await run(2_000)
    expect([server.list(DIRECT).length, server.list(GROUP).map((m) => (m.content as { text: string }).text)]).toEqual([21, ['陈一']])
    await run(10_000)
    expect(refused).toBeLessThan(5)
    await run(55_000)
    expect(wang.state).toBe('online')
    expect(await wang.store.listPending()).toEqual([])
    const group = server.list(GROUP).map((m) => (m.content as { text: string }).text)
    expect(group).toEqual(['陈一', '张一', '张二', '张三', '引用'])
    expect((server.list(GROUP).at(-1)!.content as { quote?: { msg_id: string } }).quote?.msg_id).toBe(quoted)
  })

  it('只剩别人的、他一直占着额度：看过的马上报已读，先回到在线；等的时候少读库；他的额度恢复后存完', async () => {
    const { server, all, wang, zhang, chen } = await office()
    for (const t of all) t.down()
    for (let i = 0; i < 5; i++) await zhang.sync.sendMessage(GROUP, 'text', text(`张 ${i}`))
    await run(300)
    await wang.direct.view(GROUP)
    await chen.sync.sendMessage(GROUP, 'text', text('陈'))
    await run(300)
    const until = Date.now() + 10 * 60_000
    const handle = server.handle.bind(server)
    server.handle = (u, t, d) => {
      const at = t === 'sync.offline' ? d.items.findIndex((x) => decodeRaw(x.raw)?.sender_id === 21) : -1
      if (at < 0 || Date.now() >= until) return handle(u, t, d)
      if (at) handle(u, t, { ...d, items: d.items.slice(0, at) })
      return Promise.reject(new WsRequestError('rate_limited', '', { retry_after: 1, sender_id: 21 }))
    }
    const pending = vi.spyOn(wang.store, 'listPending')
    wang.back()
    await run(2_000)
    expect(server.reads).toEqual([{ user: 9, conv_id: GROUP, read_seq: 5 }])
    expect([wang.state, wang.direct.resync.progress]).toEqual(['online', undefined])
    pending.mockClear()
    await run(60_000)
    expect(pending.mock.calls.length).toBeLessThan(30)
    expect(server.list(GROUP)).toHaveLength(5)
    await run(9 * 60_000 + 10_000)
    expect([server.list(GROUP).length, await wang.store.listPending()]).toEqual([6, []])
  })

  it('看过的里有一条没能存档：其余的照样报已读，不一直等它的序号', async () => {
    const { server, all, wang, zhang } = await office()
    for (const t of all) t.down()
    const bad = await zhang.sync.sendMessage(GROUP, 'text', text('不给存档的'))
    await zhang.sync.sendMessage(GROUP, 'text', text('照常的'))
    await run(300)
    await wang.direct.view(GROUP)
    server.judge = (_, id) => (id === bad ? { reason: 'invalid_content' } : undefined)
    wang.back()
    await run(3_000)
    expect([server.reads, wang.direct.viewed.size]).toEqual([[{ user: 9, conv_id: GROUP, read_seq: 1 }], 0])
  })

  it('文件先上传再补传；file_mismatch 时不带文件再交一次；进度把文件也算进去', async () => {
    const { server, all, wang } = await office()
    for (const t of all) t.down()
    const file = { id: 0, name: '现场照片.zip', size: 10, mime: 'application/zip', sha256: 'c0'.repeat(32), path: 'C:\\x.zip' }
    const good = await wang.sync.sendMessage(DIRECT, 'file', { file })
    const bad = await wang.sync.sendMessage(DIRECT, 'file', { file: { ...file, name: '对不上.zip' } })
    await wang.sync.sendMessage(DIRECT, 'text', text('发你了'))
    await run(300)
    const upload = vi.fn(async (m: { id: string }) => (m.id === good ? 88 : 89))
    ;(wang.direct.resync as unknown as { opts: { upload: unknown } }).opts.upload = upload
    server.judge = (item) => (item.file_id === 89 ? { reason: 'file_mismatch' } : undefined)
    const seen: string[] = []
    wang.direct.onChange(() => {
      const p = wang.direct.resync.progress
      if (p) seen.push(`${p.done}/${p.messages + p.files}`)
    })
    wang.back()
    await run(100)
    expect(upload).toHaveBeenCalledTimes(2)
    expect(seen).toContain('0/5')
    expect(seen).toContain('5/5')
    expect(server.list(DIRECT).map((m) => (m.content as { file?: { id: number } }).file?.id).sort()).toEqual([0, 88, undefined])
    const mine = await wang.sync.listMessages(DIRECT)
    expect(mine.find((m) => m.id === good)).toMatchObject({ content: { file: { id: 88 } }, p2p: { state: 'archived', path: 'C:\\x.zip' } })
    expect(mine.find((m) => m.id === bad)?.p2p?.state).toBe('archived')
  })
})

describe('补传前后的边界', () => {
  it('已读：降级时看过的上报，遇到没看过的就停', async () => {
    const { server, all, wang, zhang, chen } = await office()
    for (const t of all) t.down()
    await wang.sync.sendMessage(GROUP, 'text', text('看过的'))
    await run(300)
    await zhang.direct.view(GROUP)
    expect((await zhang.badge(GROUP))[0]).toBe(0)
    zhang.link.up = false
    await chen.sync.sendMessage(GROUP, 'text', text('张伟没收到的'))
    await run(300)
    wang.back()
    chen.back()
    await run(500)
    zhang.back()
    await run(3_000)
    expect(await zhang.texts(GROUP)).toEqual(['看过的', '张伟没收到的'])
    expect(server.reads.filter((r) => r.user === 17).map((r) => r.read_seq)).toEqual([1])
    expect((await zhang.badge(GROUP))[0]).toBe(1)
  })

  it('补传得到的序号在本机最近一页之前：不单独标上，往前翻中间不缺；翻到那一页才有序号', async () => {
    const server = new FakeServer([{ id: GROUP, type: 'group', members: [{ id: 9 }, { id: 17 }] }])
    const add = (n: number) => {
      for (let i = 0; i < n; i++) server.add({ conv_id: GROUP, id: `on${server.list(GROUP).length}`, sender_kind: 'user', sender_id: 9, kind: 'text', content: text('在线'), hlc: encodeHlc({ millis: NOW - 1e6 + server.list(GROUP).length, counter: 0 }) })
    }
    add(600)
    const [wang, zhang] = [new Terminal(server, 9), new Terminal(server, 17)]
    for (const t of [wang, zhang]) await t.login()
    await run()
    for (const t of [wang, zhang]) t.down()
    const id = await wang.sync.sendMessage(GROUP, 'text', text('直连的'))
    await run(300)
    wang.back()
    await run(500)
    add(300)
    zhang.back()
    await run(3_000)
    const local = async () => (await zhang.sync.listMessages(GROUP)).find((m) => m.id === id)
    const seqs = async () => (await zhang.sync.listMessages(GROUP)).flatMap((m) => m.seq ?? []).sort((a, b) => a - b)
    expect([(await local())?.seq, (await local())?.p2p?.state, (await seqs())[0]]).toEqual([undefined, 'archived', 702])
    await zhang.sync.putHistory(server.list(GROUP).slice(501, 701))
    expect([(await local())?.seq, await zhang.sync.store.listPending()]).toEqual([601, []])
    expect(await seqs()).toEqual(Array.from({ length: 400 }, (_, i) => 502 + i))
  })

  it('重新登录时已经在线、本地还有上次没补传的：在后台补传，不显示补传中', async () => {
    const server = new FakeServer([{ id: DIRECT, type: 'direct', members: [{ id: 9 }, { id: 17 }] }])
    const wang = new Terminal(server, 9)
    const hlc = encodeHlc({ millis: NOW - 60_000, counter: 0 })
    const signed = { v: 1, id: '0193f2c4-7a1e-7c3b-9f00-2b6c1d4e5f60', conv_id: DIRECT, sender_id: 9, device_id: 'dv_9', cert_serial: 's-dv_9', kind: 'text', content: text('上次的'), hlc }
    const raw = btoa(String.fromCharCode(...new TextEncoder().encode(JSON.stringify(signed))))
    await wang.store.putMessage(toStored(signed, { raw, sig: 'x' }, { now: NOW }))
    const states: string[] = []
    wang.client.onStateChange((s) => states.push(s))
    await wang.login()
    await run(500)
    expect(server.list(DIRECT)).toHaveLength(1)
    expect(await wang.store.listPending()).toEqual([])
    expect(states).toEqual(['online'])
  })

  it('本机已经恢复、对方还在降级：收到的直连消息在后台补传，不重复', async () => {
    const { server, all, wang, zhang } = await office()
    for (const t of all) t.down()
    zhang.back()
    await run(100)
    await wang.sync.sendMessage(DIRECT, 'text', text('你那边好了吗'))
    await run(3_000)
    expect(server.list(DIRECT)).toHaveLength(1)
    expect(zhang.state).toBe('online')
    wang.back()
    await run(1_000)
    expect(server.list(DIRECT)).toHaveLength(1)
    expect(await wang.texts(DIRECT)).toEqual(['你那边好了吗'])
    expect(await wang.store.listPending()).toEqual([])
  })
})

describe('消息编号被占用', () => {
  /** 21 用 msg 的编号在 convId 里发一条。 */
  const occupy = (server: FakeServer, id: string, convId: number, sender = 21) =>
    server.add({ conv_id: convId, id, sender_kind: 'user', sender_id: sender, kind: 'text', content: text('占编号的'), hlc: encodeHlc({ millis: Date.now(), counter: 0 }), origin: 'online' })
  const state = async (t: Terminal, convId = GROUP) => (await t.sync.listMessages(convId)).map((m) => [(m.content as { text: string }).text, m.p2p?.state, m.p2p?.reason])

  it('别的会话占着：自己发的换编号、按原来的内容和时间重新签名再补传，只有一条；引用它的跟着换', async () => {
    const { server, wang, zhang, chen } = await office()
    for (const t of [wang, zhang, chen]) t.down()
    const id = await wang.sync.sendMessage(GROUP, 'text', text('周五前交付'))
    await run(300)
    const before = await wang.last(GROUP)
    await wang.sync.sendMessage(GROUP, 'text', { text: '补一句', quote: { msg_id: id } })
    await run(300)
    occupy(server, id, DIRECT, 17)
    const batches: string[] = []
    server.judge = (item) => (batches.push(decodeRaw(item.raw)!.id), undefined)
    // 回复还没交：先交原来那条
    const reply = await wang.last(GROUP)
    await wang.sync.patchMessage(GROUP, reply.id, (m) => ({ ...m, p2p: { ...m.p2p!, state: 'rejected' } }))
    wang.back()
    await run(2_000)
    const [own, answer] = await wang.sync.listMessages(GROUP)
    expect(own!.id).not.toBe(id)
    expect(batches).toEqual([id, own!.id])
    expect(own).toMatchObject({ seq: 1, hlc: before.hlc, content: text('周五前交付'), p2p: { state: 'archived', was: id } })
    expect((answer!.content as { quote: { msg_id: string } }).quote.msg_id).toBe(own!.id)
    expect(server.list(GROUP)).toMatchObject([{ id: own!.id, sender_id: 9, hlc: before.hlc, content: text('周五前交付') }])
    expect(((await wang.sync.getConversation(GROUP))?.last_msg as { id: string }).id).not.toBe(id)
    expect(await wang.store.listPending()).toEqual([])
  })

  it.each([[false, [2, 1]], [true, [1, 1, 1]]])('同一批里两个会话有相同的编号（其中一条的发送者额度用完：%s）：结果各归各的，被占用的那条换编号重新补传', async (limited, batches) => {
    const { server, wang, zhang, chen } = await office()
    for (const t of [wang, zhang, chen]) t.down()
    const id = await wang.sync.sendMessage(GROUP, 'text', text('周五前交付'))
    await run(300)
    await zhang.direct.send({ msgId: id, convId: DIRECT, kind: 'text', content: text('单聊里的'), hlc: encodeHlc({ millis: Date.now() - 60_000, counter: 0 }) })
    await run(300)
    expect((await wang.store.listPending()).map((m) => [m.conv_id, m.id])).toEqual([[DIRECT, id], [GROUP, id]])
    const until = limited ? Date.now() + 5_000 : 0
    const handle = server.handle.bind(server)
    server.handle = (u, t, d) => {
      if (t !== 'sync.offline' || Date.now() >= until) return handle(u, t, d)
      if (d.items.length > 1) handle(u, t, { ...d, items: d.items.slice(0, 1) }) // 排在前面的已经入库
      return Promise.reject(new WsRequestError('rate_limited', '', { retry_after: 5, sender_id: 9 }))
    }
    wang.back()
    await run(9_000)
    expect(server.batches).toEqual(batches)
    expect(server.list(DIRECT)).toMatchObject([{ id, sender_id: 17, content: text('单聊里的') }])
    expect(server.list(GROUP)).toMatchObject([{ sender_id: 9, content: text('周五前交付') }])
    expect(await wang.sync.listMessages(GROUP)).toMatchObject([{ id: server.list(GROUP)[0]!.id, seq: 1, p2p: { state: 'archived', was: id } }])
    expect(await wang.sync.listMessages(DIRECT)).toMatchObject([{ id, seq: 1, p2p: { state: 'archived' } }])
  })

  /** 降级时 9 发一条，17 和 9 各引用它回复；随后编号被 21 占在 at 里。 */
  async function replied(at: number) {
    const all = await office()
    const { server, wang, zhang, chen } = all
    for (const t of [wang, zhang, chen]) t.down()
    const id = await wang.sync.sendMessage(GROUP, 'text', text('周五前交付'))
    await run(300)
    for (const [t, words] of [[zhang, '张同意'], [wang, '王补一句']] as const) {
      await t.sync.sendMessage(GROUP, 'text', { text: words, quote: { msg_id: id } })
      await run(300)
    }
    occupy(server, id, at)
    /** 存档里各条引用的是谁的哪一条。 */
    const quotes = () => {
      const list = server.list(GROUP)
      return Object.fromEntries(list.map((m) => {
        const { text: words, quote } = m.content as { text: string; quote?: { msg_id: string; sender_id: number } }
        return [words, quote ? [quote.sender_id, (list.find((x) => x.id === quote.msg_id)?.content as { text: string }).text] : '没有引用']
      }).filter(([words]) => words !== '占编号的'))
    }
    return { ...all, id, quotes }
  }

  it.each([[DIRECT, 'wang'], [DIRECT, 'zhang'], [DIRECT, '一起'], [GROUP, 'wang'], [GROUP, 'zhang'], [GROUP, '一起']])('引用了它的回复和它一起补传：引用跟着指到新的编号，不指到占编号的那条（占在会话 %i，先恢复的 %s）', async (at, first) => {
    const { wang, zhang, quotes, server } = await replied(at)
    if (first !== 'zhang') wang.back()
    if (first !== 'wang') zhang.back()
    await run(2_000)
    if (first === 'zhang') expect(quotes()).toEqual({}) // 等王恢复
    if (first === 'wang') zhang.back()
    else if (first === 'zhang') wang.back()
    await run(5_000)
    expect(quotes()).toEqual({ 周五前交付: '没有引用', 张同意: [9, '周五前交付'], 王补一句: [9, '周五前交付'] })
    await run(60_000)
    for (const t of [wang, zhang]) {
      expect(await t.store.listPending()).toEqual([])
      expect((await t.texts(GROUP)).sort()).toEqual(server.list(GROUP).map((m) => (m.content as { text: string }).text).sort())
    }
  })

  it.each([DIRECT, GROUP])('发送者一直没有恢复：等 30 秒，回复不带引用存档（占在会话 %i）', async (at) => {
    const { zhang, quotes } = await replied(at)
    zhang.back()
    await run(25_000)
    expect(zhang.state).toBe('online')
    expect(quotes()).toEqual({})
    await run(10_000)
    expect(quotes()).toEqual({ 张同意: '没有引用', 王补一句: '没有引用' })
    expect(await zhang.store.listPending()).toEqual([])
  })

  it('重新签名的原文：只换编号和引用，签名对得上新的原文', async () => {
    const { server, wang, zhang, chen } = await office()
    for (const t of [wang, zhang, chen]) t.down()
    const id = await wang.sync.sendMessage(GROUP, 'text', text('原来的'))
    await run(1_000)
    const reply = await wang.sync.sendMessage(GROUP, 'text', { text: '回复', quote: { msg_id: id } })
    await run(1_000)
    const old = new Map((await wang.store.listPending()).map((m) => [m.id, decodeRaw(m.p2p!.raw)!]))
    occupy(server, id, GROUP)
    const items: Array<{ raw: string; sig: string }> = []
    server.judge = (item) => (items.push(item), undefined)
    wang.back()
    await run(2_000)
    const own = (await wang.sync.listMessages(GROUP)).find((m) => m.p2p?.was === id)!
    expect(items.map((i) => decodeRaw(i.raw))).toEqual([{ ...old.get(id)!, id: own.id }, { ...old.get(reply)!, content: { text: '回复', quote: { msg_id: own.id, sender_id: 9 } } }])
    for (const i of items) expect(i.sig).toBe(await wang.link.sign(i.raw))
  })

  it('同一个会话里被别人占着：两条都在，本机的不被盖掉；别人发来的留着原文和签名', async () => {
    const { server, all, wang, zhang, chen } = await office()
    for (const t of all) t.down()
    const id = await wang.sync.sendMessage(GROUP, 'text', text('周五前交付'))
    await run(300)
    const { raw, sig } = (await zhang.last(GROUP)).p2p!
    occupy(server, id, GROUP)
    zhang.back()
    await run(2_000)
    expect((await state(zhang)).sort()).toEqual([['占编号的', undefined, undefined], ['周五前交付', 'rejected', 'id_conflict']].sort())
    expect((await zhang.sync.listMessages(GROUP)).find((m) => m.p2p)!.p2p).toMatchObject({ raw, sig })
    wang.back()
    chen.back()
    await run(2_000)
    expect(server.list(GROUP).map((m) => [m.sender_id, (m.content as { text: string }).text])).toEqual([[21, '占编号的'], [9, '周五前交付']])
    expect((await wang.texts(GROUP)).sort()).toEqual(['占编号的', '周五前交付'].sort())
    // 发送者换了编号补传以后，对账、翻历史都只有一条
    await zhang.sync.putHistory(server.list(GROUP))
    expect(await state(zhang)).toEqual([['周五前交付', 'archived', undefined], ['占编号的', undefined, undefined]])
  })

  // 占在别的会话、同一会话，发送者先恢复、后恢复
  it.each([[DIRECT, true], [DIRECT, false], [GROUP, true], [GROUP, false]])('发送者换了编号以后：收到过原来那条的人不会看到两条，未读不多，看过的不变成未读（占在会话 %i，发送者先恢复 %s）', async (at, first) => {
    const { server, wang, zhang, chen } = await office()
    const other = await new Terminal(server, 9, 'dv_other').login()
    const all = [wang, zhang, chen, other]
    await run()
    for (const t of all) {
      t.peersPush()
      await run()
    }
    for (const t of all) t.down()
    const id = await wang.sync.sendMessage(GROUP, 'text', text('周五前交付'))
    await run(300)
    for (const t of [zhang, chen, other]) expect((await t.last(GROUP)).id).toBe(id)
    await zhang.direct.view(GROUP)
    occupy(server, id, at)
    const squat = at === GROUP ? 1 : 0
    const rest = [zhang, chen, other]
    for (const t of first ? [wang, ...rest] : [...rest, wang]) {
      t.back()
      await run(2_000)
      // 还没等到新编号的留着，说明没有存档
      if (first || t === wang) continue
      expect(await state(t)).toContainEqual(['周五前交付', 'rejected', 'id_conflict'])
      if (t === other) rest[2] = await other.restart().login() // 重启以后也认得
    }
    const stored = server.list(GROUP).at(-1)!
    for (const t of rest) {
      const mine = (await t.sync.listMessages(GROUP)).filter((m) => m.sender_id === 9)
      expect(mine).toMatchObject([{ id: stored.id, seq: 1 + squat, p2p: { state: 'archived', was: id } }])
      expect((await t.store.listPending()).length).toBe(0)
      expect(((await t.sync.getConversation(GROUP))?.last_msg as { id: string }).id).toBe((await t.last(GROUP)).id)
    }
    expect([await chen.badge(GROUP), await chen.sync.hadDirect(stored)]).toEqual([[1, false], true]) // 占编号的那条是他自己发的
    // 张看过原来那条；占编号的那条他没看过，不能替他报已读
    const reads = server.reads.filter((r) => r.user === 17 && r.conv_id === GROUP).map((r) => r.read_seq)
    expect([reads, (await zhang.badge(GROUP))[0] > 0, zhang.direct.viewed.size]).toEqual([squat ? [] : [1], !!squat, 0])
  })

  it('内容不一样的、别人发的不当成同一条；晚于服务端时钟的改早了也认得', async () => {
    const { server, wang, zhang } = await office({ 9: 60_000 }) // 发送者的时钟快了一分钟
    for (const t of [wang, zhang]) t.down()
    await wang.sync.sendMessage(GROUP, 'text', text('周五前交付'))
    await run(300)
    const { hlc } = await wang.last(GROUP)
    const add = (sender_id: number, words: string, at = hlc) => server.add({ conv_id: GROUP, id: uuid7(), sender_kind: 'user', sender_id, kind: 'text', content: text(words), hlc: at, origin: 'p2p' })
    add(9, '周六前交付')
    add(21, '周五前交付')
    const early = add(9, '周五前交付', encodeHlc({ millis: Date.now() - 60_000, counter: 0 })) // 早先说过的同样的话
    const clamped = add(9, '周五前交付', encodeHlc({ millis: Date.now(), counter: 1 }))
    server.judge = () => ({ reason: 'id_conflict' })
    zhang.set('online')
    await run(2_000)
    const list = await zhang.sync.listMessages(GROUP)
    expect([list.length, list.find((m) => m.p2p)?.id, list.some((m) => m.id === early.id)]).toEqual([4, clamped.id, true])
  })

  it.each([true, false])('收到的人时钟慢 2 秒：发送者换了编号以后照样只有一条，看过的不变成未读，不再提醒（发送者先恢复 %s）', async (first) => {
    const { server, wang, zhang } = await office({ 17: -2_000 })
    for (const t of [wang, zhang]) t.down()
    const id = await wang.sync.sendMessage(DIRECT, 'text', text('周五前交付'))
    await run(300)
    expect((await zhang.last(DIRECT)).hlc).not.toBe((await wang.last(DIRECT)).hlc) // 本机存的改早过
    await zhang.direct.view(DIRECT)
    occupy(server, id, GROUP)
    for (const t of first ? [wang, zhang] : [zhang, wang]) {
      t.back()
      await run(2_000)
    }
    const stored = server.list(DIRECT).at(-1)!
    expect(await zhang.sync.listMessages(DIRECT)).toMatchObject([{ id: stored.id, seq: 1, p2p: { state: 'archived', was: id } }])
    expect([await zhang.badge(DIRECT), await zhang.sync.hadDirect(stored)]).toEqual([[0, false], true])
  })

  it('看过的几条接连并到新编号上：一直报到最后一条，记录清干净', async () => {
    const { server, wang, zhang } = await office()
    for (const t of [wang, zhang]) t.down()
    for (let i = 0; i < 5; i++) {
      occupy(server, await wang.sync.sendMessage(DIRECT, 'text', text(`第 ${i} 条`)), GROUP)
      await run(300)
    }
    await zhang.direct.view(DIRECT)
    zhang.back()
    await run(2_000)
    const undo = slow(server, zhang, 20, 1)
    wang.back()
    await run(5_000)
    undo()
    expect(server.reads.filter((r) => r.user === 17 && r.conv_id === DIRECT).at(-1)?.read_seq).toBe(5)
    expect([await zhang.badge(DIRECT), zhang.direct.viewed.size]).toEqual([[0, false], 0])
  })

  it('后台还在等别人的额度：看过的那条换编号到了，马上报已读', async () => {
    const { server, wang, zhang, chen } = await office()
    for (const t of [wang, zhang, chen]) t.down()
    const id = await wang.sync.sendMessage(DIRECT, 'text', text('周五前交付'))
    await run(300)
    await zhang.direct.view(DIRECT)
    await chen.sync.sendMessage(GROUP, 'text', text('等额度的'))
    await run(300)
    occupy(server, id, GROUP, 9)
    const until = Date.now() + 600_000
    const handle = server.handle.bind(server)
    server.handle = (u, t, d) => {
      if (t !== 'sync.offline' || Date.now() >= until || !d.items.some((i) => decodeRaw(i.raw)!.sender_id === 21)) return handle(u, t, d)
      return Promise.reject(new WsRequestError('rate_limited', '', { retry_after: 600, sender_id: 21 }))
    }
    zhang.back()
    await run(5_000)
    expect([zhang.state, zhang.direct.resync.pending]).toEqual(['online', true])
    wang.back()
    await run(5_000)
    expect(server.reads).toContainEqual({ user: 17, conv_id: DIRECT, read_seq: 1 })
    expect(await zhang.badge(DIRECT)).toEqual([0, false])
  })

  it('看过的那条过了保留期、本机删掉了：不一直记着', async () => {
    const { server, wang, zhang } = await office()
    for (const t of [wang, zhang]) t.down()
    await wang.sync.sendMessage(DIRECT, 'text', text('很久以前的'))
    await run(300)
    await zhang.direct.view(DIRECT)
    server.judge = () => ({ reason: 'retention_expired' })
    zhang.back()
    await run(2_000)
    expect([await zhang.texts(DIRECT), zhang.direct.viewed.size]).toEqual([[], 0])
  })

  it('一批里很多条编号被占用：整个会话只读几遍；以后来一条补传的，不把它们逐条查一遍', async () => {
    const { server, wang, zhang } = await office()
    for (const t of [wang, zhang]) t.down()
    const first = await wang.sync.sendMessage(DIRECT, 'text', text('第 0 条'))
    for (let i = 1; i < 100; i++) await wang.sync.sendMessage(DIRECT, 'text', text(`第 ${i} 条`))
    await run(20_000)
    expect(await zhang.texts(DIRECT)).toHaveLength(100)
    server.judge = () => ({ reason: 'id_conflict' })
    const list = vi.spyOn(zhang.store, 'listMessages')
    const meta = vi.spyOn(zhang.store, 'putMeta')
    zhang.back()
    await run(3_000)
    expect((await state(zhang, DIRECT)).filter(([, s]) => s === 'rejected')).toHaveLength(100)
    expect(list.mock.calls.length).toBeLessThan(10)
    expect(meta.mock.calls.filter(([k]) => k === 'p2p.taken').length).toBeLessThan(5)
    const get = vi.spyOn(zhang.store, 'getMessage')
    const push = (words: string, hlc: string) => server.add({ conv_id: DIRECT, id: uuid7(), sender_kind: 'user', sender_id: 9, kind: 'text', content: text(words), hlc, origin: 'p2p' })
    push('普通的', encodeHlc({ millis: Date.now(), counter: 0 }))
    await run(100)
    expect(get.mock.calls.length).toBeLessThan(10)
    // 换了编号的照样认得
    push('第 0 条', (await wang.store.getMessage(DIRECT, first))!.hlc)
    await run(100)
    expect(await zhang.texts(DIRECT)).toHaveLength(101)
  })

  it('发送者的时钟快，被占用的很多：来一条补传的，内容不同的不查库；内容相同的、已经撤回的照样认得', async () => {
    const { server, wang, zhang } = await office({ 9: 3600_000 })
    for (const t of [wang, zhang]) t.down()
    for (let i = 0; i < 100; i++) await wang.sync.sendMessage(DIRECT, 'text', text(`第 ${i} 条`))
    await run(20_000)
    server.judge = () => ({ reason: 'id_conflict' })
    zhang.back()
    await run(3_000)
    expect((await state(zhang, DIRECT)).filter(([, s]) => s === 'rejected')).toHaveLength(100)
    const get = vi.spyOn(zhang.store, 'getMessage')
    const push = async (words: string, over: Partial<StoredMessage> = {}) => {
      get.mockClear()
      server.add({ conv_id: DIRECT, id: uuid7(), sender_kind: 'user', sender_id: 9, kind: 'text', content: text(words), hlc: encodeHlc({ millis: Date.now(), counter: 0 }), origin: 'p2p', ...over })
      await run(100)
      return [get.mock.calls.length < 10, (await zhang.sync.listMessages(DIRECT)).length]
    }
    expect(await push('另外说的')).toEqual([true, 101])
    expect(await push('第 60 条')).toEqual([true, 101])
    expect((await push('', { content: undefined, recalled: { by_kind: 'user', by: 9, at: '' } }))[1]).toBe(101)
  })

  it.each([['关掉再打开', 20], ['关掉再打开', 100], ['退出登录再登录', 20], ['退出登录再登录', 100]] as const)('一批编号被占用，标到一半%s（%i 毫秒）：换了编号的到了以后不重复', async (how, ms) => {
    const { server, wang, zhang } = await office()
    for (const t of [wang, zhang]) t.down()
    for (let i = 0; i < 100; i++) await wang.sync.sendMessage(DIRECT, 'text', text(`第 ${i} 条`))
    await run(20_000)
    const sent = await wang.sync.listMessages(DIRECT)
    server.judge = () => ({ reason: 'id_conflict' })
    const put = vi.spyOn(zhang.store, 'putMessage')
    const marked = () => put.mock.calls.filter(([m]) => m.p2p?.state === 'rejected').length
    const undo = slow(server, zhang, 0, 1)
    zhang.back()
    for (let i = 0; i < 5_000 && !marked(); i++) await run(1)
    await run(ms)
    expect([marked() > 1, marked() < 100]).toEqual([true, true])
    let again = zhang
    if (how === '关掉再打开') again = zhang.restart()
    else {
      zhang.set('connecting')
      await Promise.all([zhang.direct.stop(), zhang.sync.stop(), run(1_000)])
    }
    undo()
    await again.login()
    await run(5_000)
    for (const m of sent) server.add({ conv_id: DIRECT, id: uuid7(), sender_kind: 'user', sender_id: 9, kind: 'text', content: m.content, hlc: m.hlc, origin: 'p2p' })
    await run(5_000)
    expect((await again.texts(DIRECT)).sort()).toEqual(sent.map((m) => (m.content as { text: string }).text).sort())
  })

  it('同一批里正文一样、时间都被服务端改早的两条：各并各的', async () => {
    const { server, wang, zhang } = await office({ 9: 60_000 })
    for (const t of [wang, zhang]) t.down()
    for (let i = 0; i < 2; i++) await wang.sync.sendMessage(DIRECT, 'text', text('收到'))
    await run(1_000)
    server.judge = () => ({ reason: 'id_conflict' })
    for (let i = 0; i < 2; i++) server.add({ conv_id: DIRECT, id: uuid7(), sender_kind: 'user', sender_id: 9, kind: 'text', content: text('收到'), hlc: encodeHlc({ millis: Date.now(), counter: i }), origin: 'p2p' })
    zhang.back()
    await run(2_000)
    expect((await zhang.sync.listMessages(DIRECT)).map((m) => [m.seq, m.p2p?.state])).toEqual([[1, 'archived'], [2, 'archived']])
  })

  it('翻历史取回占了编号的那条，和已经标成未能存档的：都不盖掉本机的', async () => {
    const { server, wang, zhang } = await office()
    zhang.down()
    wang.down()
    const id = await wang.sync.sendMessage(DIRECT, 'text', text('直连的'))
    await run(300)
    const theirs = { ...(await wang.last(DIRECT)), seq: 1, sender_id: 17, content: text('占编号的'), p2p: undefined }
    await wang.sync.putHistory([theirs])
    expect((await wang.texts(DIRECT)).sort()).toEqual(['占编号的', '直连的'].sort())
    await zhang.sync.patchMessage(DIRECT, id, (m) => ({ ...m, p2p: { ...m.p2p!, state: 'rejected', reason: 'id_conflict' } }))
    await zhang.sync.putHistory([theirs])
    expect((await state(zhang, DIRECT)).sort()).toEqual([['占编号的', undefined, undefined], ['直连的', 'rejected', 'id_conflict']].sort())
    expect(server.list(DIRECT)).toEqual([])
  })

  it('占着编号的那条又撤回了：本机这条的内容照常', async () => {
    const { server, wang, zhang } = await office()
    for (const t of [wang, zhang]) t.down()
    const id = await wang.sync.sendMessage(DIRECT, 'text', text('周五前交付'))
    await run(300)
    const other = occupy(server, id, DIRECT, 17)
    Object.assign(other, { content: undefined, recalled: { by_kind: 'user', by: 17, at: '' } })
    const notice = { conv_id: DIRECT, seq: 2, id: 'r1', sender_kind: 'system', sender_id: 0, kind: 'system', origin: 'online', hlc: other.hlc, content: { event: 'recall', actor_kind: 'user', actor_id: 17, msg_id: id } }
    // 撤回的通知先到
    wang.set('online')
    wang.push({ t: 'msg.push', d: notice })
    await run(3_000)
    expect(server.list(DIRECT).at(-1)).toMatchObject({ sender_id: 9, content: text('周五前交付') })
    const own = (await wang.sync.listMessages(DIRECT)).find((m) => m.p2p)!
    expect([own.content, own.recalled]).toEqual([text('周五前交付'), undefined])
  })

  it('服务端说已经有了、却在别的会话里：同样处理，不当成已存档', async () => {
    const { server, wang, zhang } = await office()
    for (const t of [wang, zhang]) t.down()
    const id = await wang.sync.sendMessage(DIRECT, 'text', text('周五前交付'))
    await run(300)
    server.judge = (_, x) => (x === id ? { result: 'exists', conv_id: GROUP, seq: 5 } : undefined)
    zhang.back()
    await run(2_000)
    expect(await state(zhang, DIRECT)).toEqual([['周五前交付', 'rejected', 'id_conflict']])
    expect((await zhang.last(DIRECT)).p2p?.sig).toBeTruthy()
    wang.back()
    await run(2_000)
    expect(server.list(DIRECT)).toMatchObject([{ sender_id: 9, content: text('周五前交付') }])
  })

  it('只换一次；重新登录换过设备编号、签不了的不再补传：都留着原文，标成未能存档', async () => {
    const { server, wang, zhang } = await office()
    wang.down()
    zhang.down()
    await wang.sync.sendMessage(DIRECT, 'text', text('一直被占'))
    await run(300)
    server.judge = () => ({ reason: 'id_conflict' })
    wang.back()
    await run(2_000)
    expect(server.batches).toEqual([1, 1])
    expect(await state(wang, DIRECT)).toEqual([['一直被占', 'rejected', 'id_conflict']])
    wang.down()
    await wang.sync.sendMessage(DIRECT, 'text', text('换了设备'))
    await run(300)
    wang.link.cert = { ...wang.link.cert!, device_id: 'dv_new' }
    wang.direct.trust.cert = wang.link.cert
    wang.back()
    await run(2_000)
    expect(server.batches).toEqual([1, 1, 1])
    expect((await state(wang, DIRECT)).at(-1)).toEqual(['换了设备', 'rejected', 'id_conflict'])
    expect((await wang.last(DIRECT)).p2p?.raw).toBeTruthy()
    expect(await wang.store.listPending()).toEqual([])
  })

  it('签名出错：过 30 秒再试；换到一半退出的接着换，不多出一条', async () => {
    const { server, wang } = await office()
    wang.down()
    const id = await wang.sync.sendMessage(DIRECT, 'text', text('周五前交付'))
    await run(300)
    const old = await wang.last(DIRECT)
    occupy(server, id, GROUP)
    const sign = wang.link.sign
    wang.link.sign = async () => Promise.reject(new Error('通道没有准备好'))
    wang.back()
    await run(2_000)
    expect(await state(wang, DIRECT)).toEqual([['周五前交付', 'pending', undefined]])
    // 新的已经写下、旧的还没删
    await wang.store.putMessage(old)
    wang.link.sign = sign
    await run(31_000)
    expect(server.list(DIRECT)).toHaveLength(1)
    expect(await state(wang, DIRECT)).toEqual([['周五前交付', 'archived', undefined]])
  })
})
