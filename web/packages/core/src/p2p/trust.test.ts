import type { Frame, P2PPeersPush } from '@im/protocol'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { compareMessageOrder } from '../hlc'
import type { RestClient } from '../rest'
import { createMemorySyncStore } from '../store-adapter'
import { Reach } from './reach'
import { FakeLink, FakeNet } from './test-link'
import { Trust } from './trust'

const NOW = Date.UTC(2027, 0, 11, 1, 30)
const HOUR = 3600_000
const self = { user_id: 9, device_id: 'dv_me' }
const net = new FakeNet()
const peersFrame = (d: Partial<P2PPeersPush>): Frame => ({ t: 'p2p.peers', d: { full: false, peers: [], generated_at: 't1', ...d } })
const crlFrame = (n: number, ...serials: string[]): Frame => ({
  t: 'event.push',
  d: { kind: 'ca_crl', crl_number: n, updated_at: '', revoked: serials.map((serial) => ({ serial, user_id: 1, device_id: 'x', revoked_at: '', reason: 'kicked' })) },
})

function setup(issued = false) {
  const store = createMemorySyncStore(compareMessageOrder)
  const link = new FakeLink(net, self, issued)
  let serial = 0
  const post = vi.fn(async () => ({ cert: `c${++serial}`, chain: ['ca'], serial: `c${serial}`, renew_after: new Date(Date.now() + 24 * HOUR).toISOString() }))
  const get = vi.fn(async () => ({ root_pem: 'root', device_ca_pem: 'ca' }))
  const members = vi.fn(async (_id: number) => ({ items: [{ user: { id: 9, display_name: '王强' }, role: 'member' }] }))
  const make = () => new Trust({ link, store, rest: { get, post } as unknown as RestClient, convs: { members } })
  return { store, link, post, members, make, trust: make() }
}

beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(NOW)
})
afterEach(() => vi.useRealTimers())

describe('设备证书', () => {
  it('上线后没有证书就申请，24 小时后续期，断线期间不申请', async () => {
    const { trust, post, link } = setup()
    await trust.load(self)
    expect(trust.ready).toBe(false)
    trust.setOnline(true)
    await vi.advanceTimersByTimeAsync(0)
    expect(trust.cert?.serial).toBe('c1')
    expect(trust.ready).toBe(true)
    trust.setOnline(false)
    await vi.advanceTimersByTimeAsync(30 * HOUR)
    expect(post).toHaveBeenCalledTimes(1)
    trust.setOnline(true)
    await vi.advanceTimersByTimeAsync(0)
    expect(post).toHaveBeenCalledTimes(2)
    await vi.advanceTimersByTimeAsync(24 * HOUR)
    expect([post.mock.calls.length, link.csrs]).toEqual([3, 3])
    trust.stop()
  })

  it('申请失败隔 10 分钟再试；断线重连、反复推送 ca_renew 也不会更频繁', async () => {
    const { trust, post } = setup()
    vi.spyOn(console, 'warn').mockImplementation(() => undefined)
    post.mockRejectedValue(new Error('503'))
    await trust.load(self)
    for (let i = 0; i < 59; i++) {
      trust.setOnline(false)
      trust.setOnline(true)
      await trust.onPush({ t: 'event.push', d: { kind: 'ca_renew', reason: 'expiring' } })
      await vi.advanceTimersByTimeAsync(60_000)
    }
    expect(post).toHaveBeenCalledTimes(6)
    trust.stop()
  })

  it('换了设备 CA 立即重新申请；过期 3 天内还能用，被吊销就不能', async () => {
    const { trust, post, link } = setup(true)
    await trust.load(self)
    expect(trust.ready).toBe(true)
    await trust.onPush({ t: 'event.push', d: { kind: 'ca_renew', reason: 'ca_rotated' } })
    expect(post).toHaveBeenCalledTimes(1)
    trust.cert = { ...link.cert!, not_after: new Date(NOW - 71 * HOUR).toISOString() }
    expect(trust.ready).toBe(true)
    trust.cert = { ...link.cert!, not_after: new Date(NOW - 73 * HOUR).toISOString() }
    expect(trust.ready).toBe(false)
    trust.cert = link.cert
    await trust.onPush(crlFrame(1, link.cert!.serial))
    expect(trust.ready).toBe(false)
    trust.stop()
  })
})

describe('吊销列表和地址表', () => {
  it('吊销列表只留版本最大的一份，重启后读得回来', async () => {
    const { trust, link, make } = setup(true)
    await trust.load(self)
    await trust.onPush(crlFrame(42, 'aa', 'bb'))
    await trust.onPush(crlFrame(41, 'cc'))
    expect(link.revoked).toEqual(['aa', 'bb'])
    link.revoked = []
    const again = make()
    await again.load(self)
    expect(link.revoked).toEqual(['aa', 'bb'])
    expect([again.isRevoked('bb'), again.isRevoked('cc')]).toEqual([true, false])
  })

  it('本地数据在两帧之间才读完：已经收到的帧不丢', async () => {
    const { trust } = setup(true)
    await trust.onPush(peersFrame({ full: true, part: 1, parts: 2, peers: [net.peer(1, 'a')] }))
    await trust.load(self)
    trust.setOnline(true)
    await trust.onPush(peersFrame({ full: true, part: 2, parts: 2, peers: [net.peer(2, 'b')] }))
    expect([...trust.peers.keys()]).toEqual(['a', 'b'])
    trust.stop()
  })

  it('全量收齐全部分帧才替换；没收齐就断线的保留旧表；增量覆盖和删除', async () => {
    const { trust, link, make } = setup(true)
    const [a, b, c] = [net.peer(1, 'a'), net.peer(2, 'b'), net.peer(3, 'c')]
    await trust.load(self)
    await trust.onPush(peersFrame({ full: true, part: 1, parts: 1, peers: [a, b] }))
    await trust.onPush(peersFrame({ full: true, part: 1, parts: 2, peers: [c], generated_at: 't2' }))
    expect([...trust.peers.keys()]).toEqual(['a', 'b'])
    trust.setOnline(false)
    await trust.onPush(peersFrame({ full: true, part: 2, parts: 2, peers: [], generated_at: 't2' }))
    expect([...trust.peers.keys()]).toEqual(['a', 'b'])
    await trust.onPush(peersFrame({ peers: [c, { ...a, p2p_port: 47200 }], removed: [{ user_id: 2, device_id: 'b' }] }))
    expect(link.peers.map((p) => p.device_id)).toEqual(['a', 'c'])
    const again = make()
    await again.load(self)
    expect(again.peers.get('a')?.p2p_port).toBe(47200)
    expect(again.peers.size).toBe(2)
  })
})

describe('群成员名单', () => {
  it('没有缓存、人数变了、超过一天才重新取；已退出的群、单聊不取', async () => {
    const { trust, members, store } = setup(true)
    await trust.load(self)
    trust.setOnline(true)
    const convs = [
      { id: 1, type: 'group', max_seq: 0, member_count: 1 },
      { id: 2, type: 'group', max_seq: 0, status: 'left' },
      { id: 3, type: 'direct', max_seq: 0 },
    ]
    for (const c of convs) await store.putConversation(c)
    await trust.fillMembers(convs)
    await trust.fillMembers(convs)
    expect(members.mock.calls).toEqual([[1]])
    expect((await trust.membersOf(1))?.items).toEqual([{ id: 9, role: 'member', name: '王强' }])
    await store.putConversation({ id: 1, member_count: 2 })
    await trust.fillMembers(await store.listConversations())
    vi.setSystemTime(NOW + 25 * HOUR)
    await trust.fillMembers(convs)
    expect(members).toHaveBeenCalledTimes(3)
    vi.setSystemTime(NOW) // 电脑时钟往回调：存下的时刻比现在晚
    await trust.fillMembers(convs)
    expect((await trust.membersOf(1))?.at).toBe(NOW)
    trust.stop()
  })

  const groups = (from: number, count: number) => Array.from({ length: count }, (_, i) => ({ id: from + i, type: 'group', max_seq: 0, member_count: 1 }))
  async function online(convs: ReturnType<typeof groups>) {
    const all = setup(true)
    for (const c of convs) await all.store.putConversation(c)
    await all.trust.load(self)
    all.trust.setOnline(true)
    return { ...all, asked: () => all.members.mock.calls.map(([id]) => id) }
  }

  it('上线后一次取一个，取满 10 个歇 5 秒；这时新进的群排到最前面', async () => {
    const convs = groups(1, 25)
    const { trust, store, asked } = await online([...convs, ...groups(99, 1)])
    void trust.fillMembers(convs)
    await vi.advanceTimersByTimeAsync(4900)
    expect(asked()).toHaveLength(10)
    await store.putMeta('p2p.members.99', { at: Date.now() - 1000, items: [{ id: 9, role: 'member', name: '' }] }) // 上次在群里时存的
    trust.wantMembers(99, 1)
    await vi.advanceTimersByTimeAsync(100)
    expect(asked()).toHaveLength(20)
    expect(asked()).toContain(99)
    await vi.advanceTimersByTimeAsync(5000)
    expect([...asked()].sort((a, b) => a - b)).toEqual([...convs.map((c) => c.id), 99])
    trust.stop()
  })

  it('断线就停，剩下的等下次上线再查；取过的不再取', async () => {
    const convs = groups(1, 25)
    const { trust, asked } = await online(convs)
    void trust.fillMembers(convs)
    await vi.advanceTimersByTimeAsync(0)
    trust.setOnline(false)
    await vi.advanceTimersByTimeAsync(60_000)
    expect(asked()).toHaveLength(10)
    trust.setOnline(true)
    void trust.fillMembers(convs)
    await vi.advanceTimersByTimeAsync(5000)
    expect(asked()).toEqual(convs.map((c) => c.id))
    trust.stop()
  })

  it('没取到的排到最后再试一次；还不行就等下次上线，人数没变也要取', async () => {
    const { trust, members, asked } = await online(groups(1, 3))
    members.mockRejectedValueOnce(new Error('忙'))
    await trust.fillMembers(groups(1, 3))
    expect(asked()).toEqual([1, 2, 3, 1])
    members.mockClear()
    members.mockRejectedValue(new Error('忙'))
    trust.wantMembers(1, 1)
    await vi.advanceTimersByTimeAsync(60_000)
    expect(asked()).toEqual([1, 1])
    expect((await trust.membersOf(1))?.items).toHaveLength(1)
    trust.setOnline(false)
    trust.setOnline(true)
    members.mockResolvedValue({ items: [] })
    await trust.fillMembers(groups(1, 3))
    expect(asked()).toEqual([1, 1, 1])
    trust.stop()
  })

  it('没上线时知道成员变了：先记着，上线后取', async () => {
    const { trust, asked } = await online(groups(1, 2))
    await trust.fillMembers(groups(1, 2))
    trust.setOnline(false)
    trust.wantMembers(2, 1)
    await vi.advanceTimersByTimeAsync(10)
    expect(asked()).toEqual([1, 2])
    trust.setOnline(true)
    await trust.fillMembers(groups(1, 2))
    expect(asked()).toEqual([1, 2, 2])
    trust.stop()
  })

  it('成员变了、名单没取到就退出：再打开、上线后取一次，取到以后不再取', async () => {
    const { trust, members, make, store, asked } = await online(groups(1, 1))
    await trust.fillMembers(groups(1, 1))
    members.mockRejectedValue(new Error('忙'))
    await store.putConversation({ id: 1, max_seq: 1 })
    trust.wantMembers(1, 1)
    await vi.advanceTimersByTimeAsync(10)
    expect(asked()).toEqual([1, 1, 1])
    trust.stop()
    members.mockClear()
    members.mockResolvedValue({ items: [{ user: { id: 17, display_name: '' }, role: 'member' }] })
    for (const times of [1, 1]) {
      const again = make()
      await again.load(self)
      again.setOnline(true)
      await again.fillMembers(await store.listConversations())
      expect(members).toHaveBeenCalledTimes(times)
      expect((await again.membersOf(1))?.items.map((m) => m.id)).toEqual([17])
      again.stop()
    }
  })

  it('标成过期时正好取到了新的：不盖掉', async () => {
    const { trust, store } = await online([])
    const get = store.getMeta.bind(store)
    let release = (): void => undefined
    await store.putMeta('p2p.members.7', { at: NOW - 1000, seq: 0, items: [{ id: 9, role: 'member', name: '' }] })
    store.getMeta = async (key) => {
      const saved = await get(key)
      await new Promise<void>((r) => (release = r))
      return saved
    }
    trust.setOnline(false)
    trust.wantMembers(7, 1)
    await trust.putMembers(7, { items: [{ user: { id: 17, display_name: '' }, role: 'member' }] } as never, trust.askMembers(1))
    release()
    await vi.advanceTimersByTimeAsync(10)
    for (const list of [await trust.membersOf(7), await get('p2p.members.7')]) expect(list).toMatchObject({ at: NOW, items: [{ id: 17 }] })
    trust.stop()
  })

  /** 甲：打开群时取的，成员变化之前发出；乙：知道成员变了以后排队取的。乙的响应由用例给。 */
  async function twice() {
    const all = await online(groups(1, 1))
    const list = (id: number) => ({ items: [{ user: { id, display_name: '' }, role: 'member' }] })
    const waiting: Array<{ ok(id: number): void; fail(): void }> = []
    all.members.mockImplementation(() => new Promise((resolve, reject) => waiting.push({ ok: (id) => resolve(list(id)), fail: () => reject(new Error('忙')) })))
    const { trust, store } = all
    const open = (seq = 0) => {
      const ask = trust.askMembers(seq)
      return (id: number) => trust.putMembers(1, list(id) as never, ask)
    }
    const first = open()
    await store.putConversation({ id: 1, max_seq: 1 })
    trust.wantMembers(1, 1)
    await vi.advanceTimersByTimeAsync(10)
    const ids = async () => (await trust.membersOf(1))?.items.map((m) => m.id)
    return { ...all, first, open, waiting, ids }
  }

  it.each(['先发先回、后发后回', '后发先回、先发后回'])('成员变化前后各取了一次，%s：留下后发出的', async (order) => {
    const { trust, first, waiting, ids, asked } = await twice()
    if (order.startsWith('先')) await first(9)
    waiting[0]!.ok(17)
    await vi.advanceTimersByTimeAsync(10)
    if (order.startsWith('后')) await first(9)
    await vi.advanceTimersByTimeAsync(6000)
    expect([await ids(), asked()]).toEqual([[17], [1]])
    trust.stop()
  })

  it.each(['失败之前', '失败之后'])('后发出的失败了，先发出的在它%s才回来：仍会重取', async (when) => {
    const { trust, first, waiting, ids } = await twice()
    vi.setSystemTime(NOW + 1000) // 写进来的时刻比成员变化晚，也不能当作新的
    if (when === '失败之前') await first(9)
    waiting[0]!.fail()
    await vi.advanceTimersByTimeAsync(0)
    if (when === '失败之后') await first(9)
    await vi.advanceTimersByTimeAsync(10)
    waiting[1]!.ok(17)
    await vi.advanceTimersByTimeAsync(10)
    expect(await ids()).toEqual([17])
    trust.stop()
  })

  it('打开群时取到了更新的，先发出的后回来：不盖掉', async () => {
    const { trust, open, waiting, ids } = await twice()
    await open(2)(21)
    waiting[0]!.ok(17)
    await vi.advanceTimersByTimeAsync(10)
    expect(await ids()).toEqual([21])
    trust.stop()
  })
})

describe('局域网可达', () => {
  it('150 秒没有动静就不算；人数按人算，不含本人；广播看到的地址先试', () => {
    const reach = new Reach()
    const a = net.peer(1, 'a')
    expect(reach.sighted({ user_id: 1, device_id: 'a', addr: '10.9.9.9:47100' })).toBe(true)
    expect(reach.sighted({ user_id: 1, device_id: 'a', addr: '10.9.9.9:47100' })).toBe(false)
    reach.ok({ user_id: 1, device_id: 'a2' })
    reach.ok({ user_id: 2, device_id: 'b' })
    reach.ok({ user_id: 9, device_id: 'mine' })
    expect(reach.count(9)).toEqual({ total: 2, lan: 1, other: 1 })
    expect(reach.target(a).addrs).toEqual(['10.9.9.9:47100', '10.0.0.1:47100'])
    reach.failed({ user_id: 1, device_id: 'a' })
    expect([reach.device('a'), reach.justFailed('a'), reach.user(1)]).toEqual([false, true, true])
    expect(reach.target(a).addrs).toEqual(['10.0.0.1:47100'])
    vi.setSystemTime(NOW + 150_000)
    expect(reach.count(9).total).toBe(0)
  })
})
