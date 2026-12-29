import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { encodeHlc, parseHlc } from '../hlc'
import { uuid7 } from '../uuid7'
import { encodeRaw } from './message'
import { FakeServer, Terminal } from './test-terminal'

const DIRECT = 1
const GROUP = 2
const SELF = 3
const run = (ms = 0) => vi.advanceTimersByTimeAsync(ms)

/** 王强（9，两台终端）、张伟（17）、陈晨（21）；单聊 9–17，三人的群，王强的文件传输助手。 */
async function office(prefetch = false) {
  const server = new FakeServer([
    { id: DIRECT, type: 'direct', members: [{ id: 9 }, { id: 17 }] },
    { id: GROUP, type: 'group', members: [{ id: 9, role: 'owner' }, { id: 17 }, { id: 21 }] },
    { id: SELF, type: 'self', members: [{ id: 9 }] },
  ])
  server.prefetch = prefetch
  const [wang, wang2, zhang, chen] = [new Terminal(server, 9), new Terminal(server, 9, 'dv_9b'), new Terminal(server, 17), new Terminal(server, 21)]
  const all = [wang, wang2, zhang, chen]
  for (const t of all) await t.login()
  await run()
  return { server, wang, wang2, zhang, chen, all }
}
const text = (t: string) => ({ text: t })
const hlcAt = (ms: number) => encodeHlc({ millis: ms, counter: 0 })

beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(Date.UTC(2027, 0, 11, 6, 5))
})
afterEach(() => vi.useRealTimers())

describe('降级时的发送', () => {
  it('在线时新进的群，没打开过、没重连过就断网：照样能发能收', async () => {
    const { server, all, wang, zhang, chen } = await office()
    server.convs.push({ id: 4, type: 'group', members: [{ id: 9, role: 'owner' }, { id: 17 }] })
    server.add({ conv_id: 4, id: uuid7(), sender_kind: 'system', kind: 'system', content: { action: 'group_created' }, hlc: hlcAt(Date.now()), origin: 'online' } as never)
    await run()
    for (const t of all) t.down()
    await wang.sync.sendMessage(4, 'text', text('新群里说一句'))
    await run(300)
    await zhang.sync.sendMessage(4, 'text', text('收到'))
    await run(300)
    for (const t of [wang, zhang]) expect((await t.texts(4)).filter(Boolean)).toEqual(['新群里说一句', '收到'])
    expect((await chen.texts(4)).filter(Boolean)).toEqual([])
  })

  /** 群 5：王强和张伟。陈晨不在里面。 */
  async function pair() {
    const all = await office(true)
    all.server.convs.push({ id: 5, type: 'group', members: [{ id: 9, role: 'owner' }, { id: 17 }] })
    const five = all.server.convs.at(-1)!
    all.server.event(5, 'group_created', [])
    await run()
    return { ...all, five }
  }

  it('被移出后群里换过人，又被拉回来，没打开过就断网：新来的人发的收得到', async () => {
    const { server, all, wang, zhang, chen, five } = await pair()
    five.members = [{ id: 17, role: 'owner' }]
    server.event(5, 'member_removed', [9], [9])
    await run()
    expect((await wang.sync.getConversation(5))?.status).toBe('removed')
    five.members = [{ id: 17, role: 'owner' }, { id: 21 }]
    server.event(5, 'members_added', [21])
    five.members.push({ id: 9 })
    server.event(5, 'members_added', [9])
    await run()
    for (const t of all) t.down()
    await chen.sync.sendMessage(5, 'text', text('我是新来的'))
    await run(300)
    for (const t of [wang, zhang]) expect((await t.last(5)).content).toEqual(text('我是新来的'))
  })

  it('断线期间一进一出，人数没变：重新上线后换成新名单', async () => {
    const { server, all, wang, chen, five } = await pair()
    wang.set('reconnecting')
    five.members = [{ id: 9, role: 'owner' }, { id: 21 }]
    server.event(5, 'member_removed', [17])
    server.event(5, 'members_added', [21])
    wang.back()
    await run()
    for (const t of all) t.down()
    await chen.sync.sendMessage(5, 'text', text('我是新来的'))
    await run(300)
    expect((await wang.last(5)).content).toEqual(text('我是新来的'))
  })

  it('第一次登录有很多群：每个群只取一次名单，每 10 个歇 5 秒', async () => {
    const server = new FakeServer(Array.from({ length: 35 }, (_, i) => ({ id: i + 1, type: 'group', members: [{ id: 9 }, { id: 17 }] })))
    server.prefetch = true
    for (const { id } of server.convs) for (const e of ['members_added', 'admins_added', 'admins_removed']) server.event(id, e, [17])
    const wang = new Terminal(server, 9)
    const members = vi.spyOn(wang.client.convs, 'members')
    await wang.login()
    for (const n of [10, 20, 30, 35, 35]) {
      await run(n === 10 ? 4900 : 5000)
      expect(members).toHaveBeenCalledTimes(n)
    }
    expect(new Set(members.mock.calls.map(([id]) => id)).size).toBe(35)
  })

  it('单聊：发给对方和自己的其他终端，对方写进本地才算送达', async () => {
    const { all, wang, wang2, zhang, chen } = await office()
    for (const t of all) t.down()
    expect(wang.link.discovering).toBe(true)
    const incoming: string[] = []
    zhang.sync.onDirect((m) => incoming.push(m.id))
    wang2.sync.onDirect((m) => incoming.push(m.id))
    const id = await wang.sync.sendMessage(DIRECT, 'text', text('现在走直连'))
    await run(300)
    expect(await zhang.texts(DIRECT)).toEqual(['现在走直连'])
    expect(await wang2.texts(DIRECT)).toEqual(['现在走直连'])
    expect(await chen.texts(DIRECT)).toEqual([])
    expect(incoming).toEqual([id]) // 自己的另一台终端不提醒
    const mine = await wang.last(DIRECT)
    expect(mine).toMatchObject({ origin: 'p2p', p2p: { state: 'pending' } })
    expect(mine.local).toBeUndefined()
    expect(mine.p2p?.acks?.map((a) => a.device_id).sort()).toEqual(['dv_17', 'dv_9b'])
    // 收到的一方保存的原文和签名一模一样，才能替发送方补传
    const theirs = await zhang.last(DIRECT)
    expect([theirs.p2p?.raw, theirs.p2p?.sig]).toEqual([mine.p2p?.raw, mine.p2p?.sig])
    expect((await zhang.badge(DIRECT))[0]).toBe(1)
    expect((await wang2.badge(DIRECT))[0]).toBe(0)
    expect(wang.direct.reach.count(9)).toMatchObject({ total: 2 })
  })

  it('对方不在线：留在发件箱，每 30 秒重试；发现对方上线马上补发，按顺序、不重复', async () => {
    const { all, wang, zhang } = await office()
    zhang.link.up = false
    for (const t of all) t.down()
    await wang.sync.sendMessage(DIRECT, 'text', text('第一条'))
    await wang.sync.sendMessage(DIRECT, 'text', text('第二条'))
    await run(1_000)
    expect((await wang.direct.waiting()).get(DIRECT)).toBe(2)
    zhang.link.up = true
    await run(30_000)
    expect(await zhang.texts(DIRECT)).toEqual(['第一条', '第二条'])
    expect((await wang.direct.waiting()).size).toBe(0)

    zhang.link.up = false
    await wang.sync.sendMessage(DIRECT, 'text', text('第三条'))
    await run(100)
    zhang.link.up = true
    zhang.link.hello(wang.link)
    await run(100)
    expect(await zhang.texts(DIRECT)).toEqual(['第一条', '第二条', '第三条'])
    await run(120_000)
    expect(await zhang.texts(DIRECT)).toHaveLength(3)
  })

  it('群聊：逐一发给每个成员，没发到的不重试，等服务端补发', async () => {
    const { all, wang, zhang, chen } = await office()
    chen.link.up = false
    for (const t of all) t.down()
    await wang.sync.sendMessage(GROUP, 'text', text('大家先别重启'))
    await run(300)
    expect(await zhang.texts(GROUP)).toEqual(['大家先别重启'])
    chen.link.up = true
    await run(90_000)
    expect(await chen.texts(GROUP)).toEqual([])
    expect((await wang.last(GROUP)).p2p?.acks).toHaveLength(2)
  })

  it('大群同时最多发 32 个', async () => {
    const members = Array.from({ length: 80 }, (_, i) => ({ id: i + 1 }))
    const server = new FakeServer([{ id: GROUP, type: 'group', members }])
    const all = members.map((m) => new Terminal(server, m.id))
    for (const t of all) await t.login()
    await run()
    let busy = 0
    let most = 0
    all[0]!.link.gate = async () => {
      most = Math.max(most, ++busy)
      await new Promise((r) => setTimeout(r, 50))
      busy -= 1
    }
    for (const t of all) t.down()
    await all[0]!.sync.sendMessage(GROUP, 'text', text('通知'))
    await run(1_000)
    expect(most).toBe(32)
    expect((await all[0]!.last(GROUP)).p2p?.acks).toHaveLength(79)
  })

  it('断线后、进入降级前发的消息：用原来的 ID 和时间改走直连', async () => {
    const { all, wang, zhang } = await office()
    for (const t of all) t.set('reconnecting')
    const id = await wang.sync.sendMessage(DIRECT, 'text', text('在吗'))
    const before = await wang.last(DIRECT)
    expect(before.local?.status).toBe('sending')
    await run(30_000)
    for (const t of all) t.set('degraded')
    await run(300)
    expect(await zhang.last(DIRECT)).toMatchObject({ id, hlc: before.hlc, content: { text: '在吗' } })
    expect((await wang.last(DIRECT)).local).toBeUndefined()
  })

  it('没有证书、不能直连的内容：留在发送队列里，服务端恢复后照常发出', async () => {
    const { server, all, wang, zhang } = await office()
    for (const t of all) t.down()
    await wang.sync.sendMessage(DIRECT, 'sticker', { file: { id: 5 } })
    wang.direct.trust.cert = undefined
    await wang.sync.sendMessage(DIRECT, 'text', text('没有证书'))
    await run(300)
    expect(await zhang.sync.listMessages(DIRECT)).toEqual([])
    wang.back()
    await run(300)
    expect(server.list(DIRECT).map((m) => m.kind)).toEqual(['sticker', 'text'])
  })
})

describe('降级时的接收', () => {
  /** 张伟的终端直接发一条自己拼的消息给王强；返回对方的答复。 */
  async function forge(over: Record<string, unknown> = {}, tamper = false) {
    const o = await office()
    for (const t of o.all) t.down()
    const { zhang, wang } = o
    const signed = { id: uuid7(), conv_id: DIRECT, sender_id: 17, device_id: 'dv_17', cert_serial: 's-dv_17', kind: 'text', content: text('你好') as unknown, hlc: hlcAt(Date.now()), ...over }
    const raw = encodeRaw(signed)!
    const sig = tamper ? 'xx' : await zhang.link.sign(raw)
    const send = () => zhang.link.request(zhang.direct.reach.target(o.server.net.peer(9, 'dv_9')), 'p2p.msg', { raw, sig }).then(() => 'ok', (e: { code?: string }) => e.code ?? 'closed')
    return { ...o, send, stored: () => wang.sync.listMessages((over.conv_id as number) ?? DIRECT) }
  }

  it('同一条发两次：只存一份，两次都确认', async () => {
    const { send, stored, wang } = await forge()
    expect([await send(), await send()]).toEqual(['ok', 'ok'])
    expect(await stored()).toHaveLength(1)
    expect((await wang.badge(DIRECT))[0]).toBe(1)
  })

  it('编号已经是别的消息的：不确认，发送者那边不算送达；恢复后两条都在', async () => {
    const { server, wang, zhang, chen, all } = await office()
    for (const t of all) t.down()
    let go!: () => void
    const gate = new Promise<void>((resolve) => (go = resolve))
    chen.link.gate = () => gate
    const id = await chen.sync.sendMessage(GROUP, 'text', text('陈晨的'))
    const raw = encodeRaw({ id, conv_id: GROUP, sender_id: 17, device_id: 'dv_17', cert_serial: 's-dv_17', kind: 'text', content: text('张伟的'), hlc: hlcAt(Date.now()) })!
    await zhang.link.request(zhang.direct.reach.target(server.net.peer(9, 'dv_9')), 'p2p.msg', { raw, sig: await zhang.link.sign(raw) })
    go()
    await run(1_000)
    const { p2p } = await chen.last(GROUP)
    expect(p2p!.acks?.map((a) => a.device_id).sort()).toEqual(['dv_17', 'dv_9b'])
    expect(p2p!.refused).toEqual([{ user_id: 9, device_id: 'dv_9', code: 'id_conflict' }])
    expect(await wang.texts(GROUP)).toEqual(['张伟的'])
    for (const t of all) t.back()
    await run(10_000)
    expect((await wang.texts(GROUP)).sort()).toEqual(['张伟的', '陈晨的'].sort())
  })

  it('同一个人用同一个编号发了别的内容：不确认，留着先收到的；已经存档、撤回了的照常确认', async () => {
    const f = await forge()
    expect(await f.send()).toBe('ok')
    const [first] = await f.stored()
    const other = encodeRaw({ id: first!.id, conv_id: DIRECT, sender_id: 17, device_id: 'dv_17', cert_serial: 's-dv_17', kind: 'text', content: text('别的'), hlc: first!.hlc })!
    const target = f.zhang.direct.reach.target(f.server.net.peer(9, 'dv_9'))
    await expect(f.zhang.link.request(target, 'p2p.msg', { raw: other, sig: await f.zhang.link.sign(other) })).rejects.toMatchObject({ code: 'id_conflict' })
    expect(await f.wang.texts(DIRECT)).toEqual(['你好'])
    const archived = { ...first!, seq: 1, sender_kind: 'user', p2p: undefined }
    for (const over of [{}, { content: undefined, recalled: { by_kind: 'user', by: 17, at: '' } }]) {
      await f.wang.store.putMessage({ ...archived, ...over })
      expect(await f.send()).toBe('ok')
    }
    await f.wang.store.putMessage({ ...archived, sender_id: 21, recalled: undefined })
    expect(await f.send()).toBe('id_conflict')
  })

  it('编号和本机还没发出去的一样：不收，本机那条不动', async () => {
    const id = uuid7()
    const f = await forge({ conv_id: GROUP, id })
    const mine = { conv_id: GROUP, id, sender_kind: 'user', sender_id: 9, kind: 'sticker', content: {}, hlc: hlcAt(1), local: { status: 'failed' as const } }
    await f.wang.store.putMessage(mine)
    expect(await f.send()).toBe('id_conflict')
    expect(await f.stored()).toEqual([mine])
  })

  it('一次补发 150 条积压的消息全部收下；一个人连着发太多就先不收，过一会再收，不影响别人', async () => {
    const { wang, zhang, chen, all } = await office()
    for (const t of all) t.down()
    zhang.link.up = false
    for (let i = 0; i < 150; i++) await wang.sync.sendMessage(DIRECT, 'text', text(`第 ${i} 条`))
    zhang.link.up = true
    wang.direct.reach.failed(wang.server.net.peer(17, 'dv_17'))
    zhang.link.hello(wang.link)
    await run(300)
    expect(await zhang.sync.listMessages(DIRECT)).toHaveLength(150)

    for (let i = 0; i < 300; i++) await wang.sync.sendMessage(DIRECT, 'text', text(`又 ${i} 条`))
    await run(300)
    const got = (await zhang.sync.listMessages(DIRECT)).length
    expect(got).toBeGreaterThanOrEqual(200)
    expect(got).toBeLessThan(210)
    await chen.sync.sendMessage(GROUP, 'text', text('别人发的'))
    await run(300)
    expect(await zhang.texts(GROUP)).toEqual(['别人发的'])
    // 没收下的留在对方的发件箱里，一条不少、顺序不变
    await run(60_000)
    const texts = await zhang.texts(DIRECT)
    expect([texts.length, texts.at(-1)]).toEqual([450, '又 299 条'])
  })

  it('签名不对、冒充别人：拒收，不入库', async () => {
    for (const f of [await forge({}, true), await forge({ sender_id: 21 }), await forge({ device_id: 'dv_x' })]) {
      expect(await f.send()).toBe('bad_signature')
      expect(await f.stored()).toEqual([])
    }
  })

  it('格式不对、没有的会话、不是联系人、不在群里：按表里的 code 拒收', async () => {
    expect(await (await forge({ kind: 'sticker' })).send()).toBe('bad_format')
    expect(await (await forge({ conv_id: 99 })).send()).toBe('conv_unknown')
    const hidden = await forge()
    hidden.wang.contacts.delete(17)
    expect(await hidden.send()).toBe('not_contact')
    const left = await forge({ conv_id: GROUP })
    await left.wang.direct.trust.putMembers(GROUP, { items: [{ user: { id: 9, display_name: '' }, role: 'owner' }] })
    expect(await left.send()).toBe('not_member')
    expect(await (await forge({ conv_id: GROUP, content: { text: '@所有人', mention_all: true } })).send()).toBe('not_allowed')
  })

  it('已被吊销的终端：不管消息写的是几点，收到时已在吊销列表里就拒收', async () => {
    const f = await forge({ hlc: hlcAt(Date.UTC(2027, 0, 1)) })
    // 连接是吊销前建好的，绕过握手时的检查，只看收消息时查不查
    const revoke = { t: 'event.push', d: { kind: 'ca_crl', crl_number: 9, updated_at: '', revoked: [{ serial: 's-dv_17', user_id: 17, device_id: 'dv_17', revoked_at: '2027-01-11T06:00:00Z', reason: 'kicked' }] } }
    f.wang.push(revoke)
    await run()
    f.wang.link.revoked = []
    expect(await f.send()).toBe('revoked')
    expect(await f.stored()).toEqual([])
    // 原文里写一个没被吊销的旧序列号也不行
    const old = await forge({ cert_serial: 'old' })
    old.wang.push(revoke)
    await run()
    old.wang.link.revoked = []
    expect(await old.send()).toBe('revoked')
  })

  it('时间错乱的终端：消息照收，但不把本机的时钟带到将来', async () => {
    const f = await forge({ hlc: hlcAt(Date.now() + 365 * 86_400_000) })
    expect(await f.send()).toBe('ok')
    expect(parseHlc((await f.stored())[0]!.hlc).millis).toBe(Date.now())
    expect(parseHlc(f.wang.sync.hlc.now()).millis).toBe(Date.now())
  })

  it('地址表之外的广播不理会；退出登录后不再接受，证书删掉', async () => {
    const { wang, zhang, send } = await forge()
    wang.direct.trust.peers.delete('dv_17')
    zhang.link.hello(wang.link)
    expect(wang.direct.reach.device('dv_17')).toBe(false)
    await wang.direct.stop()
    expect(await send()).toBe('closed')
    expect(wang.link.cert).toBeUndefined()
  })
})
