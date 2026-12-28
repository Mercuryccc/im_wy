import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { encodeHlc } from '../hlc'
import { WsRequestError } from '../ws'
import { decodeRaw, toStored } from './message'
import { FakeServer, Terminal } from './test-terminal'

const DIRECT = 1
const GROUP = 2
const run = (ms = 0) => vi.advanceTimersByTimeAsync(ms)
const text = (t: string) => ({ text: t })
const NOW = Date.UTC(2027, 0, 11, 6, 5)

async function office() {
  const server = new FakeServer([
    { id: DIRECT, type: 'direct', members: [{ id: 9 }, { id: 17 }] },
    { id: GROUP, type: 'group', members: [{ id: 9, role: 'owner' }, { id: 17 }, { id: 21 }] },
  ])
  const [wang, zhang, chen] = [new Terminal(server, 9), new Terminal(server, 17), new Terminal(server, 21)]
  const all = [wang, zhang, chen]
  for (const t of all) await t.login()
  await run()
  return { server, wang, zhang, chen, all }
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

  it('有个发送者的额度用完：别人的照样存档；引用了他的等他的先存；额度恢复后全部存完，引用还在', async () => {
    const { server, all, wang, zhang, chen } = await office()
    for (const t of all) t.down()
    const quoted = await zhang.sync.sendMessage(GROUP, 'text', text('张一'))
    await run(100)
    for (const words of ['张二', '张三']) await zhang.sync.sendMessage(GROUP, 'text', text(words))
    await run(100)
    for (let i = 0; i < 20; i++) await wang.sync.sendMessage(DIRECT, 'text', text(`我的 ${i}`))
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
    expect([server.list(DIRECT).length, server.list(GROUP).map((m) => (m.content as { text: string }).text)]).toEqual([20, ['陈一']])
    await run(10_000)
    expect(refused).toBeLessThan(5)
    await run(55_000)
    expect(wang.state).toBe('online')
    expect(await wang.store.listPending()).toEqual([])
    const group = server.list(GROUP).map((m) => (m.content as { text: string }).text)
    expect(group).toEqual(['陈一', '张一', '张二', '张三', '引用'])
    expect((server.list(GROUP).at(-1)!.content as { quote?: { msg_id: string } }).quote?.msg_id).toBe(quoted)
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
