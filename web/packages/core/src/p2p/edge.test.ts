/** 降级直连里靠时间先后才碰得到的情况：启动途中连上服务器、发到一半恢复、换过证书、补传只成了一部分等。 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createDesktopSyncStore, type Invoke } from '../desktop-store'
import { compareMessageOrder, encodeHlc, HlcClock } from '../hlc'
import { createMemorySyncStore, type StoredMessage } from '../store-adapter'
import { uuid7 } from '../uuid7'
import { toStored } from './message'
import { FakeServer, Terminal } from './test-terminal'

const DIRECT = 1
const GROUP = 2
const NOW = Date.UTC(2027, 0, 11, 6, 5)
const run = (ms = 0) => vi.advanceTimersByTimeAsync(ms)
const text = (t: string) => ({ text: t })
const wait = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms))

const newServer = () =>
  new FakeServer([
    { id: DIRECT, type: 'direct', members: [{ id: 9 }, { id: 17 }] },
    { id: GROUP, type: 'group', members: [{ id: 9, role: 'owner' }, { id: 17 }, { id: 21 }] },
  ])

async function office() {
  const server = newServer()
  const [wang, zhang, chen] = [new Terminal(server, 9), new Terminal(server, 17), new Terminal(server, 21)]
  const all = [wang, zhang, chen]
  for (const t of all) await t.login()
  await run()
  return { server, wang, zhang, chen, all }
}

/** 续期：换一张现在签发的证书，密钥、地址表和名单不变。 */
function renewed(t: Terminal, serial: string): void {
  const from = Date.now() - 300_000
  t.server.validFrom.set(serial, from)
  t.link.cert = { ...t.link.cert!, serial, not_before: new Date(from).toISOString() }
  t.direct.trust.cert = t.link.cert
}

beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(NOW)
  vi.spyOn(console, 'warn').mockImplementation(() => undefined)
})
afterEach(() => {
  vi.restoreAllMocks()
  vi.useRealTimers()
})

/** 桌面端的本地库：每次读写 1 毫秒，退出登录只关库，内容还在。put 是写消息的次数。 */
function desktopStore() {
  const db = createMemorySyncStore(compareMessageOrder) as unknown as Record<string, (...a: unknown[]) => Promise<unknown>>
  const seen = { put: 0 }
  // Rust 收到的字段是 null 时删掉，内存实现里是 undefined
  const plain = (v: unknown): unknown => (v && typeof v === 'object' && !Array.isArray(v) ? Object.fromEntries(Object.entries(v).map(([k, x]) => [k, x ?? undefined])) : (v ?? undefined))
  const invoke = async (cmd: string, args?: Record<string, unknown>) => {
    if (args?.op === 'putMessage') seen.put += 1
    await wait(1)
    if (cmd !== 'local_db_call') return null
    return (await db[args!.op as string]!(...Object.values(args!.args as object).map(plain))) ?? null
  }
  return { seen, store: createDesktopSyncStore(invoke as Invoke) }
}

describe('退出登录时编号被占用的正标到一半', () => {
  it.each([0, 5, 20])('再登录后，换了编号的到了不重复（标了 %i 条以后退出）', async (after) => {
    const server = newServer()
    const { seen, store } = desktopStore()
    const [wang, zhang] = [new Terminal(server, 9), new Terminal(server, 17, undefined, store)]
    void store.open(17)
    for (const t of [wang, zhang]) await Promise.all([t.login(), run(100)])
    for (const t of [wang, zhang]) t.down()
    for (let i = 0; i < 30; i++) await wang.sync.sendMessage(DIRECT, 'text', text(`第 ${i} 条`))
    await run(10_000)
    const sent = await wang.sync.listMessages(DIRECT)
    server.judge = () => ({ reason: 'id_conflict' })
    seen.put = 0
    zhang.back()
    for (let i = 0; i < 5_000 && seen.put <= after; i++) await run(1)
    expect(seen.put).toBe(after + 1)

    zhang.set('connecting')
    await Promise.all([zhang.direct.stop(), zhang.sync.stop(), run(1_000)])
    void store.open(17)
    await Promise.all([zhang.login(), run(5_000)])
    for (const m of sent) server.add({ conv_id: DIRECT, id: uuid7(), sender_kind: 'user', sender_id: 9, kind: 'text', content: m.content, hlc: m.hlc, origin: 'p2p' })
    await run(5_000)
    const [texts] = await Promise.all([zhang.texts(DIRECT), run(100)])
    expect(texts.sort()).toEqual(sent.map((m) => (m.content as { text: string }).text).sort())
  })
})

describe('启动时本地数据还没读完就连上服务器', () => {
  it('上次没补传的消息照样补传', async () => {
    const server = newServer()
    const wang = new Terminal(server, 9)
    const signed = { v: 1, id: '0193f2c4-7a1e-7c3b-9f00-2b6c1d4e5f60', conv_id: DIRECT, sender_id: 9, device_id: 'dv_9', cert_serial: 's-dv_9', kind: 'text', content: text('上次的'), hlc: encodeHlc({ millis: NOW - 60_000, counter: 0 }) }
    await wang.store.putMessage(toStored(signed, { raw: btoa(String.fromCharCode(...new TextEncoder().encode(JSON.stringify(signed)))), sig: 'x' }, { now: NOW }))
    const open = wang.link.open
    wang.link.open = async () => (await wait(30), open())
    wang.sync.start()
    void wang.direct.start()
    await run(10)
    wang.set('online')
    await run(5_000)
    expect(server.list(DIRECT)).toHaveLength(1)
    expect(await wang.store.listPending()).toEqual([])
  })

  it('途中装好的新证书不被读到的旧证书盖掉', async () => {
    const wang = new Terminal(newServer(), 9)
    ;(wang.client.rest as unknown as { post: unknown }).post = async () => ({ cert: 's2', chain: [], renew_after: '2098-12-25T00:00:00Z' })
    const list = wang.store.listPeers
    wang.store.listPeers = async () => (await wait(200), list.call(wang.store))
    wang.sync.start()
    void wang.direct.start()
    wang.set('online')
    wang.push({ t: 'event.push', d: { kind: 'ca_renew', reason: 'ca_rotated' } })
    await run(1_000)
    expect(wang.link.cert?.serial).toBe('s2')
    expect(wang.direct.trust.cert?.serial).toBe('s2')
  })
})

describe('直连投递', () => {
  it('刚连不上、随后又发现的成员：群消息照发给他', async () => {
    const { all, wang, zhang } = await office()
    zhang.link.up = false
    for (const t of all) t.down()
    await run(1_000) // 试连过一轮，张伟连不上
    zhang.link.up = true
    zhang.link.hello(wang.link)
    await wang.sync.sendMessage(GROUP, 'text', text('刚开机的也要收到'))
    await run(300)
    expect(await zhang.texts(GROUP)).toEqual(['刚开机的也要收到'])
  })

  it('试连一轮还没结束时收到对方的广播：结束后不再标成连不上，群消息照发', async () => {
    const { all, wang, zhang } = await office()
    zhang.link.up = false
    const probe = wang.link.probe
    wang.link.probe = async (targets) => {
      const found = await probe(targets)
      await wait(20_000)
      return found
    }
    for (const t of all) t.down()
    await run(5_000)
    zhang.link.up = true
    zhang.link.hello(wang.link)
    await run(16_000)
    expect(wang.direct.reach.device('dv_17')).toBe(true)
    await wang.sync.sendMessage(GROUP, 'text', text('刚开机的也要收到'))
    await run(300)
    expect(await zhang.texts(GROUP)).toEqual(['刚开机的也要收到'])
  })

  it('上次降级没送达的，续期后仍用原来的签名再发；恢复后单聊、群聊都存得了档', async () => {
    const { server, all, wang, zhang } = await office()
    zhang.link.up = false
    for (const t of all) t.down()
    await wang.sync.sendMessage(DIRECT, 'text', text('还没送到'))
    await wang.sync.sendMessage(GROUP, 'text', text('群里的'))
    await run(300)
    const before = [await wang.last(DIRECT), await wang.last(GROUP)]
    await run(3600_000)
    server.answers = false // 恢复了一下，没来得及补传又断了
    wang.back()
    await run(100)
    renewed(wang, 's2')
    wang.down()
    zhang.link.up = true
    await run(31_000)
    expect(await zhang.last(DIRECT)).toMatchObject({ id: before[0]!.id, hlc: before[0]!.hlc, content: text('还没送到') })
    expect(await zhang.texts(GROUP)).toEqual([])
    const after = [await wang.last(DIRECT), await wang.last(GROUP)]
    expect(after[0]!.p2p?.refused).toBeUndefined()
    expect(after.map((m) => [m.p2p?.raw, m.p2p?.sig])).toEqual(before.map((m) => [m.p2p?.raw, m.p2p?.sig]))
    server.answers = true
    // 收到的人先补传，用的也是原来的签名
    for (const t of [zhang, wang]) {
      t.back()
      await run(3_000)
    }
    expect([server.list(DIRECT).length, server.list(GROUP).length]).toEqual([1, 1])
    for (const id of [DIRECT, GROUP]) expect((await wang.last(id)).p2p?.state).toBe('archived')
  })

  it('重新登录换过设备编号：以前签名的不再直连发，等补传', async () => {
    const { server, all, wang, zhang } = await office()
    zhang.link.up = false
    for (const t of all) t.down()
    await wang.sync.sendMessage(DIRECT, 'text', text('换编号前的'))
    await run(300)
    server.answers = false
    wang.back()
    await run(100)
    wang.direct.trust.cert = { ...wang.link.cert!, device_id: 'dv_9b' }
    wang.down()
    zhang.link.up = true
    await run(31_000)
    expect(await zhang.texts(DIRECT)).toEqual([])
    expect((await wang.last(DIRECT)).p2p?.refused).toBeUndefined()
  })

  it('对方拒收了：不再算“等待对方上线”', async () => {
    const { all, wang, zhang } = await office()
    for (const t of all) t.down()
    zhang.contacts.delete(9)
    await wang.sync.sendMessage(DIRECT, 'text', text('收不到的'))
    await run(300)
    expect((await wang.last(DIRECT)).p2p?.refused).toHaveLength(1)
    expect((await wang.direct.waiting()).size).toBe(0)
  })

  it('直连端口没有监听：不走直连，留在发送队列；接上网线后改走直连', async () => {
    const { all, wang, zhang } = await office()
    for (const t of all) t.down()
    wang.direct.setListening(false)
    expect(wang.direct.active()).toBe(false)
    await wang.sync.sendMessage(DIRECT, 'text', text('先等着'))
    await run(300)
    expect((await wang.last(DIRECT)).local?.status).toBe('sending')
    wang.direct.setListening(true)
    await run(300)
    expect(await zhang.texts(DIRECT)).toEqual(['先等着'])
  })

  it('降级中本机网线断了：不再说有消息等对方上线，接回来再说', async () => {
    const { wang, zhang } = await office()
    wang.down()
    zhang.link.up = false
    await wang.sync.sendMessage(DIRECT, 'text', text('等着'))
    await run(300)
    const count = async () => (await wang.direct.waiting()).get(DIRECT)
    expect(await count()).toBe(1)
    wang.direct.setListening(false)
    expect(await count()).toBeUndefined()
    wang.direct.setListening(true)
    expect(await count()).toBe(1)
  })

  it('上线时端口没有监听：服务器的地址表里没有本机，之后也不走直连', async () => {
    const wang = new Terminal(newServer(), 9)
    wang.direct.setListening(false)
    await wang.login()
    wang.direct.setListening(true)
    wang.down()
    expect(wang.direct.active()).toBe(false)
    wang.back()
    await run()
    wang.down()
    expect(wang.direct.active()).toBe(true)
  })
})

describe('恢复时只成了一部分', () => {
  it('文件传到一半断了：别的消息照样补传，文件过 30 秒再传', async () => {
    const { server, all, wang } = await office()
    let tries = 0
    ;(wang.direct.resync as unknown as { opts: { upload: unknown } }).opts.upload = async () => {
      if ((tries += 1) === 1) throw new Error('网络中断')
      return 88
    }
    for (const t of all) t.down()
    await wang.direct.sendFile(DIRECT, 'file', { file: { id: 0, name: 'a.zip', size: 3, mime: '', sha256: 'c0'.repeat(32), path: 'C:\\a.zip' } })
    await wang.sync.sendMessage(DIRECT, 'text', text('和文件无关'))
    await run(300)
    wang.back()
    await run(5_000)
    expect(wang.state).toBe('online')
    expect(server.list(DIRECT).map((m) => m.kind)).toEqual(['text'])
    await run(30_000)
    expect(tries).toBe(2)
    expect(server.list(DIRECT).map((m) => m.kind)).toEqual(['text', 'file'])
    expect(await wang.store.listPending()).toEqual([])
  })

  it('签名时恢复了：这一条在后台补传', async () => {
    const { server, all, wang } = await office()
    for (const t of all) t.down()
    const sign = wang.link.sign
    wang.link.sign = async (raw) => (await wait(50), sign(raw))
    void wang.sync.sendMessage(DIRECT, 'text', text('正好恢复'))
    await run(10)
    wang.back()
    await run(3_000)
    expect(server.list(DIRECT)).toHaveLength(1)
    expect(await wang.store.listPending()).toEqual([])
  })

  it('降级时只看了以前的未读：恢复后上报已读', async () => {
    const { server, all, wang, zhang } = await office()
    await zhang.sync.sendMessage(DIRECT, 'text', text('断线前的'))
    await run(100)
    for (const t of all) t.down()
    await wang.direct.view(DIRECT)
    wang.back()
    await run(3_000)
    expect(server.reads).toEqual([{ user: 9, conv_id: DIRECT, read_seq: 1 }])
    expect((await wang.badge(DIRECT))[0]).toBe(0)
    expect(wang.direct.viewed.size).toBe(0)
  })

  it('服务端解析不了的（id 为空）：按位置对应，标成未能存档，不再重交', async () => {
    const { server, all, wang } = await office()
    for (const t of all) t.down()
    await wang.sync.sendMessage(DIRECT, 'text', text('解析不了'))
    await run(300)
    server.judge = () => ({ id: '', reason: 'bad_format' })
    wang.back()
    await run(1_000)
    expect((await wang.last(DIRECT)).p2p).toMatchObject({ state: 'rejected', reason: 'bad_format' })
    wang.down()
    wang.back()
    await run(60_000)
    expect(server.batches).toEqual([1])
  })
})

describe('发送队列和直连', () => {
  it('改走直连的途中恢复了：每一条都到服务器，不多删', async () => {
    for (const ms of [5, 30]) {
      const { server, wang } = await office()
      wang.set('reconnecting')
      for (const t of ['一', '二', '三', '四']) await wang.sync.sendMessage(DIRECT, 'text', text(t))
      const sign = wang.link.sign
      wang.link.sign = async (raw) => (await wait(ms), sign(raw))
      const request = wang.client.wsRequest.bind(wang.client)
      wang.client.wsRequest = async (t, d) => (await wait(t === 'msg.send' ? 60 : 0), request(t, d))
      wang.set('degraded')
      await run(ms / 2)
      wang.back()
      await run(10_000)
      expect(server.list(DIRECT).map((m) => (m.content as { text: string }).text).sort()).toEqual(['一', '二', '三', '四'].sort())
      expect((await wang.sync.listMessages(DIRECT)).filter((m) => m.local || m.p2p?.state === 'pending')).toEqual([])
    }
  })

  it('降级时点“重发”：直接走直连', async () => {
    const { all, wang, zhang } = await office()
    wang.set('reconnecting')
    const id = await wang.sync.sendMessage(DIRECT, 'text', text('上次没发出去'))
    ;(wang.sync as unknown as { outbox: unknown[] }).outbox.length = 0 // 重启后只剩标成失败的消息
    await wang.sync.patchMessage(DIRECT, id, (m) => ({ ...m, local: { status: 'failed' } }))
    for (const t of all) t.down()
    await run(100)
    wang.sync.resend(DIRECT, id)
    await run(300)
    expect(await zhang.last(DIRECT)).toMatchObject({ id, content: text('上次没发出去') })
    expect((await wang.last(DIRECT)).local).toBeUndefined()
  })

  it('“重发”的消息早于现在的证书：不走直连，留在发送队列，恢复后经服务器发出', async () => {
    const { server, all, wang, zhang } = await office()
    wang.set('reconnecting')
    const id = await wang.sync.sendMessage(DIRECT, 'text', text('昨天没发出去'))
    ;(wang.sync as unknown as { outbox: unknown[] }).outbox.length = 0
    await wang.sync.patchMessage(DIRECT, id, (m) => ({ ...m, local: { status: 'failed' } }))
    wang.set('online')
    await run(86_400_000)
    renewed(wang, 's2')
    for (const t of all) t.down()
    await run(100)
    wang.sync.resend(DIRECT, id)
    await run(300)
    expect(await zhang.texts(DIRECT)).toEqual([])
    expect((await wang.last(DIRECT)).local?.status).toBe('sending')
    for (const t of all) t.back()
    await run(3_000)
    expect(server.list(DIRECT).map((m) => [m.id, m.origin])).toEqual([[id, 'online']])
    expect(await zhang.texts(DIRECT)).toEqual(['昨天没发出去'])
  })

  it('时钟慢的电脑：降级时的回复排在在线时收到的问题后面', async () => {
    const { all, wang, zhang } = await office()
    ;(wang.sync as unknown as { hlc: HlcClock }).hlc = new HlcClock({ now: () => Date.now() - 180_000 })
    await zhang.sync.sendMessage(DIRECT, 'text', text('几点开会？'))
    await run(300)
    for (const t of all) t.down()
    await wang.sync.sendMessage(DIRECT, 'text', text('三点'))
    await run(300)
    for (const t of [wang, zhang]) expect(await t.texts(DIRECT)).toEqual(['几点开会？', '三点'])
  })

  it('直连收到 @ 本人的消息：会话上有标记，看过就没了', async () => {
    const { all, wang, zhang, chen } = await office()
    for (const t of all) t.down()
    await wang.sync.sendMessage(GROUP, 'text', { text: '@用户17 十分钟后到机房', mentions: [17] })
    await run(300)
    expect((await zhang.sync.getConversation(GROUP))?.mention_local).toBe(true)
    expect((await chen.sync.getConversation(GROUP))?.mention_local).toBeUndefined()
    await zhang.direct.view(GROUP)
    expect((await zhang.sync.getConversation(GROUP))?.mention_local).toBeUndefined()
  })
})

const file = { id: 0, name: 'a.zip', size: 3, mime: '', sha256: 'c0'.repeat(32), path: 'C:\\a.zip' }
/** 每个文件上传要这么久。 */
function slowUpload(t: Terminal, ms: number): void {
  ;(t.direct.resync as unknown as { opts: { upload: unknown } }).opts.upload = async () => (await wait(ms), 88)
}

describe('恢复前后的未读和 @ 标记', () => {
  const at17 = { text: '@用户17 十分钟后到机房', mentions: [17] }

  it('没看过的：对过账、又断开都还在，补传后不重复算，看过才清', async () => {
    const { server, all, wang, zhang } = await office()
    for (const t of all) t.down()
    await wang.sync.sendMessage(GROUP, 'text', at17)
    await run(300)
    expect(await zhang.badge(GROUP)).toEqual([1, true])
    const handle = server.handle.bind(server)
    server.handle = (u, t, d) => (t === 'sync.offline' ? new Promise(() => undefined) : handle(u, t, d))
    zhang.back()
    await run(2_000)
    expect(await zhang.badge(GROUP)).toEqual([1, true])
    zhang.down()
    await run(1_000)
    expect(await zhang.badge(GROUP)).toEqual([1, true])
    server.handle = handle
    zhang.back()
    await run(3_000)
    expect(server.list(GROUP)).toHaveLength(1)
    expect(await zhang.badge(GROUP)).toEqual([1, true])
    expect((await zhang.sync.getConversation(GROUP))?.unread_local).toBe(0)
  })

  it('看过的：别人先补传、本机还在传大文件，也不再亮起来', async () => {
    const { server, all, wang, zhang } = await office()
    slowUpload(zhang, 60_000)
    for (const t of all) t.down()
    await zhang.direct.sendFile(DIRECT, 'file', { file })
    await wang.sync.sendMessage(GROUP, 'text', at17)
    await run(300)
    await zhang.direct.view(GROUP)
    wang.back()
    await run(1_000)
    zhang.back()
    await run(100)
    expect(server.reads.filter((r) => r.user === 17)).toEqual([{ user: 17, conv_id: GROUP, read_seq: 1 }])
    expect([zhang.state, await zhang.badge(GROUP)]).toEqual(['resyncing', [0, false]])
  })

  it('看过的由本机补传：从头到尾不亮；不带文件的不用等文件传完', async () => {
    const { server, all, wang, zhang } = await office()
    slowUpload(zhang, 60_000)
    for (const t of all) t.down()
    await zhang.direct.sendFile(DIRECT, 'file', { file })
    await wang.sync.sendMessage(GROUP, 'text', at17)
    await run(300)
    await zhang.direct.view(GROUP)
    const shown: unknown[] = []
    zhang.sync.onConversations(async () => shown.push(await zhang.badge(GROUP)))
    zhang.back()
    await run(5_000)
    expect([server.list(GROUP).length, server.list(DIRECT).length]).toEqual([1, 0])
    expect(shown.length).toBeGreaterThan(0)
    for (const s of shown) expect(s).toEqual([0, false])
  })

  it('本机在线、对方还在降级：开着会话收到的马上算看过，有了序号再上报', async () => {
    const { server, all, wang, zhang } = await office()
    for (const t of all) t.down()
    zhang.back()
    await run(100)
    await wang.sync.sendMessage(DIRECT, 'text', text('你那边好了吗'))
    await run(300)
    expect(await zhang.badge(DIRECT)).toEqual([1, false])
    await zhang.direct.view(DIRECT)
    expect(await zhang.badge(DIRECT)).toEqual([0, false])
    await run(3_000)
    expect(await zhang.badge(DIRECT)).toEqual([0, false])
    expect(server.reads.filter((r) => r.user === 17)).toEqual([{ user: 17, conv_id: DIRECT, read_seq: 1 }])
  })

  it('没能存档的留着未读，看过才清；过了保留期删掉的不再算', async () => {
    const { server, all, wang, zhang } = await office()
    for (const t of all) t.down()
    await wang.sync.sendMessage(DIRECT, 'text', text('不让存'))
    const old = await wang.sync.sendMessage(DIRECT, 'text', text('太早'))
    await run(300)
    server.judge = (_, id) => ({ reason: id === old ? 'retention_expired' : 'not_member' })
    zhang.back()
    await run(3_000)
    expect(await zhang.badge(DIRECT)).toEqual([1, false])
    await zhang.direct.view(DIRECT)
    expect(await zhang.badge(DIRECT)).toEqual([0, false])
  })

  it('刚恢复又断开、对账没有回应：看过的记录留着，下次上线再报', async () => {
    for (const ms of [0, 300, 900, -1]) {
      const { server, all, wang, zhang } = await office()
      await zhang.sync.sendMessage(DIRECT, 'text', text('断线前的'))
      await run(100)
      for (const t of all) t.down()
      await wang.direct.view(DIRECT)
      if (ms < 0) server.answers = false
      const handle = server.handle.bind(server)
      server.handle = (u, t, d) => (t === 'read.mark' ? new Promise(() => undefined) : handle(u, t, d))
      wang.back()
      await run(Math.abs(ms))
      wang.down()
      Object.assign(server, { answers: true, handle })
      await run(1_000)
      wang.back()
      await run(3_000)
      expect(server.reads).toEqual([{ user: 9, conv_id: DIRECT, read_seq: 1 }])
      expect(await wang.badge(DIRECT)).toEqual([0, false])
      expect(wang.direct.viewed.size).toBe(0)
    }
  })
})

describe('看过之后关掉客户端', () => {
  const at17 = { text: '@用户17 看下这个', mentions: [17] }

  it('重新打开后照样上报已读：本机先恢复、别人先恢复，再重连一次都不亮', async () => {
    for (const first of ['zhang', 'wang']) {
      const { server, all, wang, zhang } = await office()
      await wang.sync.sendMessage(GROUP, 'text', text('断线前的'))
      await run(100)
      for (const t of all) t.down()
      await wang.sync.sendMessage(GROUP, 'text', at17)
      await run(300)
      await zhang.direct.view(GROUP)
      expect(await zhang.badge(GROUP)).toEqual([0, false])
      const again = zhang.restart()
      if (first === 'wang') wang.back()
      await run(3_000)
      await again.login()
      await run(3_000)
      const reads = () => server.reads.filter((r) => r.user === 17)
      const reported = reads().length
      expect(reads().at(-1)).toEqual({ user: 17, conv_id: GROUP, read_seq: 2 })
      again.down()
      again.back()
      await run(3_000)
      expect(await again.badge(GROUP)).toEqual([0, false])
      expect(await again.store.getMeta('p2p.viewed')).toEqual([])
      expect(reads()).toHaveLength(reported)
    }
  })

  it('正在上报时退出登录：存下的记录不清空；已读位置以前的不记', async () => {
    const { server, all, wang, zhang } = await office()
    await wang.sync.sendMessage(GROUP, 'text', text('早就读过'))
    await run(100)
    await zhang.sync.markReadNow(GROUP, 1)
    for (const t of all) t.down()
    const id = await wang.sync.sendMessage(GROUP, 'text', at17)
    await run(300)
    await zhang.direct.view(GROUP)
    const saved = [[GROUP, [id]]]
    expect(await zhang.store.getMeta('p2p.viewed')).toEqual(saved)
    const handle = server.handle.bind(server)
    server.handle = async (u, t, d) => (t === 'read.mark' && (await wait(2_000)), handle(u, t, d))
    zhang.back()
    await run(1_000)
    await zhang.direct.stop()
    await run(5_000)
    expect(await zhang.store.getMeta('p2p.viewed')).toEqual(saved)
  })
})

describe('晚补传的消息序号大、时间早', () => {
  const last = async (t: Terminal) => ((await t.sync.getConversation(GROUP))!.last_msg as StoredMessage | undefined)?.id

  it('发送者的文件比后面的文字晚交：再对账，列表的最后一条仍是文字', async () => {
    const { server, all, wang, zhang } = await office()
    slowUpload(wang, 5_000)
    for (const t of all) t.down()
    await wang.direct.sendFile(GROUP, 'file', { file })
    await run(10)
    const id = await wang.sync.sendMessage(GROUP, 'text', text('附件是最新版，请看'))
    await run(300)
    wang.back()
    await run(8_000)
    expect(server.list(GROUP).map((m) => m.kind)).toEqual(['text', 'file'])
    zhang.back()
    await run(3_000)
    for (const t of [wang, zhang]) {
      expect(await last(t)).toBe(id)
      t.down()
      t.back()
      await run(3_000)
      expect(await last(t)).toBe(id)
    }
  })

  it('发送者最后才恢复：别人后来发的仍是最后一条；之后有新消息照常换', async () => {
    const { all, wang, zhang, chen } = await office()
    zhang.link.up = chen.link.up = false
    for (const t of all) t.down()
    await wang.sync.sendMessage(GROUP, 'text', text('早发的'))
    await run(1_000)
    zhang.back()
    const id = await zhang.sync.sendMessage(GROUP, 'text', text('后来的'))
    await run(1_000)
    wang.back()
    await run(3_000)
    zhang.down()
    zhang.back()
    await run(3_000)
    expect(await last(zhang)).toBe(id)
    const next = await wang.sync.sendMessage(GROUP, 'text', text('新的'))
    await run(300)
    expect(await last(zhang)).toBe(next)
  })

  /** 陈工停机时先发了一条，谁都没收到；其他人恢复后照常聊。 */
  async function early() {
    const o = await office()
    o.wang.link.up = o.zhang.link.up = false
    for (const t of o.all) t.down()
    await o.chen.sync.sendMessage(GROUP, 'text', text('陈工早发的'))
    await run(1_000)
    o.wang.back()
    o.zhang.back()
    await run(1_000)
    return o
  }

  it('离线时原文被撤回、之后又有更早的补传：重连、打开、重启后列表和会话里都没有原文', async () => {
    const { server, wang, zhang, chen } = await early()
    const id = await wang.sync.sendMessage(GROUP, 'text', text('发错群的原文'))
    await run(300)
    expect(await last(zhang)).toBe(id)
    zhang.down()
    const orig = server.list(GROUP).find((m) => m.id === id)!
    Object.assign(orig, { content: undefined, recalled: { by: 9, at: '' } })
    server.add({ conv_id: GROUP, id: 'recall-1', sender_kind: 'system', sender_id: 0, kind: 'system', content: { event: 'recall', actor_kind: 'user', actor_id: 9, msg_id: id }, hlc: wang.sync.hlc.now(), origin: 'online' } as StoredMessage)
    chen.back()
    await run(3_000)
    expect(server.list(GROUP).at(-1)!.sender_id).toBe(21)
    const saved = async (t: Terminal) => JSON.stringify([await t.sync.getConversation(GROUP), await t.sync.listMessages(GROUP)])
    zhang.back()
    await run(3_000)
    expect([await last(zhang), await saved(zhang)]).toEqual(['recall-1', expect.not.stringContaining('原文')])
    await zhang.sync.openConversation(GROUP)
    const again = zhang.restart()
    await again.login()
    await run(3_000)
    expect([await last(again), await saved(again)]).toEqual(['recall-1', expect.not.stringContaining('原文')])
  })

  it('没补齐时先显示服务端给的；撤回的正好是会话的最后一条时一起换，不看序号', async () => {
    const { server, wang, zhang, chen } = await early()
    const id = await wang.sync.sendMessage(GROUP, 'text', text('发错群的原文'))
    await run(300)
    zhang.down()
    chen.back()
    await run(3_000)
    const handle = server.handle.bind(server)
    server.handle = (u, t, d) => (u === 17 && t === 'sync.msgs' ? Promise.reject(new Error('出错')) : handle(u, t, d))
    zhang.back()
    await run(3_000)
    expect(await last(zhang)).toBe(server.list(GROUP).at(-1)!.id)
    await zhang.store.putConversation({ id: GROUP, last_msg: server.list(GROUP)[0] })
    server.handle = (u, t, d) => (t === 'msg.recall' ? { recalled: { by: 17, at: '' } } : handle(u, t, d))
    await zhang.sync.recallMessage(GROUP, id)
    expect((await zhang.sync.getConversation(GROUP))!.last_msg).toMatchObject({ id, recalled: { by: 17 } })
    expect(JSON.stringify(await zhang.sync.getConversation(GROUP))).not.toContain('原文')
  })

  it('离线时错过了几条、又有更早的补传：重连后不用打开，列表就是最晚的那条', async () => {
    const { wang, zhang, chen, server } = await early()
    await wang.sync.sendMessage(GROUP, 'text', text('第一条'))
    await run(300)
    zhang.down()
    await wang.sync.sendMessage(GROUP, 'text', text('第二条'))
    const id = await wang.sync.sendMessage(GROUP, 'text', text('第三条'))
    await run(300)
    chen.back()
    await run(3_000)
    zhang.back()
    await run(3_000)
    expect([await last(zhang), (await zhang.badge(GROUP))[0]]).toEqual([id, 4])
    // 停机时没开机、本机什么都没有的也一样
    const fresh = await new Terminal(server, 17, 'dv_new').login()
    await run(3_000)
    expect(await last(fresh)).toBe(id)
  })
})

describe('文件由发送者事后补传', () => {
  it('文件这次没传上去：引用它的（和引用它们的）也留到下次，别的照常交', async () => {
    const { server, all, wang } = await office()
    let tries = 0
    ;(wang.direct.resync as unknown as { opts: { upload: unknown } }).opts.upload = async () => {
      if ((tries += 1) === 1) throw new Error('网络中断')
      return 88
    }
    for (const t of all) t.down()
    const id = await wang.direct.sendFile(DIRECT, 'file', { file })
    await run(10)
    const reply = await wang.sync.sendMessage(DIRECT, 'text', { text: '看这个', quote: { msg_id: id } })
    await run(10)
    await wang.sync.sendMessage(DIRECT, 'text', { text: '看完了吗', quote: { msg_id: reply } })
    await wang.sync.sendMessage(DIRECT, 'text', text('别的'))
    await run(300)
    wang.back()
    await run(5_000)
    const kinds = () => server.list(DIRECT).map((m) => (m.content as { text?: string }).text ?? m.kind)
    expect([kinds(), wang.state]).toEqual([['别的'], 'online'])
    await run(31_000)
    expect(kinds()).toEqual(['别的', 'file', '看这个', '看完了吗'])
    expect(await wang.store.listPending()).toEqual([])
  })

  it('别人先交了文件消息、发送者一直传不上文件：引用它的不用等', async () => {
    const { server, all, wang, zhang } = await office()
    ;(wang.direct.resync as unknown as { opts: { upload: unknown } }).opts.upload = () => wait(60_000).then(() => Promise.reject(new Error('存储出错')))
    for (const t of all) t.down()
    const id = await wang.direct.sendFile(DIRECT, 'file', { file })
    await run(300)
    zhang.link.up = false
    await wang.sync.sendMessage(DIRECT, 'text', { text: '看这个附件', quote: { msg_id: id } })
    await run(300)
    zhang.back()
    await run(3_000)
    expect(server.list(DIRECT).map((m) => m.kind)).toEqual(['file'])
    wang.back()
    await run(3_000)
    expect(server.list(DIRECT).map((m) => m.kind)).toEqual(['file', 'text'])
    // 文件自己照样等下次再传
    await run(60_000)
    expect((await wang.store.listPending()).map((m) => m.id)).toEqual([id])
  })

  it('引用了文件消息的，等文件交了再交：先交的话服务端找不到被引用的消息', async () => {
    const { server, all, wang } = await office()
    slowUpload(wang, 5_000)
    for (const t of all) t.down()
    const id = await wang.direct.sendFile(DIRECT, 'file', { file })
    await wang.sync.sendMessage(DIRECT, 'text', { text: '看这个', quote: { msg_id: id } })
    await wang.sync.sendMessage(DIRECT, 'text', text('别的'))
    await run(300)
    wang.back()
    await run(1_000)
    const kinds = () => server.list(DIRECT).map((m) => (m.content as { text?: string }).text ?? m.kind)
    expect(kinds()).toEqual(['别的'])
    await run(6_000)
    expect(kinds()).toEqual(['别的', 'file', '看这个'])
  })

  it('接收方先补传、没点过接收：发送者补上文件后，本机过一会自动换成能下载的', async () => {
    const { server, all, wang, zhang } = await office()
    ;(wang.direct.resync as unknown as { opts: { upload: unknown } }).opts.upload = async () => (await wait(8_000), 88)
    for (const t of all) t.down()
    await wang.direct.sendFile(DIRECT, 'file', { file })
    await run(300)
    zhang.back()
    await run(1_000)
    const id = async () => ((await zhang.last(DIRECT)).content as { file: { id: number } }).file.id
    expect([server.list(DIRECT).length, await id()]).toEqual([1, 0])
    wang.back()
    await run(9_000)
    expect(await id()).toBe(0)
    await run(15_000)
    expect(await id()).toBe(88)
    expect(await zhang.store.getMeta('files.missing')).toBeUndefined()
  })

  it('发送者很久以后才恢复：本机重启后仍记得，打开会话时取回', async () => {
    const { all, server, wang, zhang } = await office()
    for (const t of all) t.down()
    await wang.direct.sendFile(DIRECT, 'file', { file })
    await run(300)
    zhang.back()
    await run(3600_000)
    ;(server.list(DIRECT)[0]!.content as { file: { id: number } }).file.id = 88
    zhang.server.answers = true
    await zhang.sync.openConversation(DIRECT)
    expect(((await zhang.last(DIRECT)).content as { file: { id: number } }).file.id).toBe(88)
  })
})
