import { afterEach, expect, inject, it, vi } from 'vitest'
import type { OfflineSyncResponse, OfflineSyncResult } from '@im/protocol'
import { DirectEngine, type StoredMessage } from '../src/index'
import type { AccountKey } from './accounts'
import { CertLink } from './direct-link'
import { ACCOUNTS, Terminal, until } from './harness'
import { freePort, start, stop, waitReady } from './server'

/** 能直连的桌面端：接法和应用相同（web/apps/client/src/im/direct.ts），先报局域网地址再登录，同步引擎启动后马上启动直连。 */
async function desktop(who: AccountKey, ip: string, port?: number): Promise<{ t: Terminal; direct: DirectEngine }> {
  const t = await Terminal.desktop(undefined, port)
  const link = new CertLink(ip)
  t.client.setLan(await link.bind())
  await t.login(who)
  t.engine.start()
  const direct = new DirectEngine({ client: t.client, sync: t.engine, link, isContact: () => true })
  opened.push(() => direct.stop(), () => t.close())
  await direct.start()
  await t.online()
  return { t, direct }
}

const opened: Array<() => Promise<void>> = []
afterEach(async () => {
  vi.restoreAllMocks()
  for (const close of opened.splice(0)) await close()
})

it('降级补传：两端断网后直连收发，恢复后各自补传同一批；服务端每条只留一份，几端内容和顺序都一样', { timeout: 120_000 }, async () => {
  const jia = await desktop('jia', '10.9.0.1')
  const yi = await desktop('yi', '10.9.0.2')
  const bing = await (await Terminal.browser()).ready('bing')
  opened.push(() => bing.close())
  const conv = (await jia.t.client.convs.createGroup({ name: '降级测试群', user_ids: [ACCOUNTS.yi.id, ACCOUNTS.bing.id] })).id
  for (const t of [jia.t, yi.t, bing]) {
    await until('群出现在列表里', () => t.engine.getConversation(conv))
    await t.engine.openConversation(conv)
  }
  // 打开群时存下成员名单（应用里是 session.ts 的 loadConversationMeta）；证书和对方的地址由服务端给
  for (const [me, other] of [[jia, yi], [yi, jia]] as const) {
    await me.direct.trust.putMembers(conv, await me.t.client.convs.members(conv))
    await until('有证书，地址表里有对方', () => me.direct.trust.ready && me.direct.trust.peers.has(other.t.client.deviceId!), 20_000)
  }
  const got = (t: Terminal, id: string): Promise<StoredMessage> => until(`有消息 ${id}`, async () => (await t.messages(conv)).find((m) => m.id === id))

  const before = await jia.t.sendText(conv, '断线前')
  for (const t of [jia.t, yi.t, bing]) await t.received(conv, before)

  // 甲、乙断网满 30 秒进入降级，丙一直在线
  for (const { t } of [jia, yi]) t.link.cut()
  for (const { t, direct } of [jia, yi]) await until('进入降级，能直连', () => t.client.state === 'degraded' && direct.active(), 45_000)
  const one = await jia.t.sendText(conv, '甲一')
  expect(await got(yi.t, one)).toMatchObject({ sender_id: ACCOUNTS.jia.id, content: { text: '甲一' }, origin: 'p2p', p2p: { state: 'pending' } })
  const online = await bing.sendText(conv, '丙在线发的')
  await bing.received(conv, online)
  const two = await yi.t.sendText(conv, '乙一')
  await got(jia.t, two)
  const three = await jia.t.sendText(conv, '甲二')
  await got(yi.t, three)
  const offline = [one, two, three]
  for (const { t } of [jia, yi]) expect((await t.engine.store.listPending()).map((m) => m.id).sort()).toEqual([...offline].sort())
  expect((await bing.messages(conv)).map((m) => m.id)).not.toContain(one)

  // 两端都准备好了才一起交：不然先交完的那一端，另一端拉到以后就不再交了
  const results: OfflineSyncResult[][] = []
  let waiting = 0
  for (const { t } of [jia, yi]) {
    const send = t.client.wsRequest
    let first = true
    vi.spyOn(t.client, 'wsRequest').mockImplementation(async (type, d) => {
      if (type !== 'sync.offline') return send(type, d)
      if (first) {
        first = false
        waiting += 1
        await until('另一端也开始补传', () => waiting === 2, 30_000)
      }
      const res = (await send(type, d)) as OfflineSyncResponse
      results.push(res.results)
      return res
    })
  }
  for (const { t } of [jia, yi]) t.link.restore()
  for (const { t } of [jia, yi]) await until('补传完，回到在线', () => t.client.state === 'online', 40_000)

  // 两端都交了全部三条，每条一端是新存的、另一端是已经有了，序号相同
  expect(results.map((r) => r.map((x) => x.id))).toEqual([offline, offline])
  for (const id of offline) {
    const both = results.flat().filter((r) => r.id === id)
    expect(both.map((r) => r.result).sort()).toEqual(['created', 'exists'])
    expect(both[0]!.seq).toBe(both[1]!.seq)
  }

  const after = await yi.t.sendText(conv, '恢复后')
  const order = [before, one, online, two, three, after] // 按发出的时间，丙在线发的排在中间
  const texts = ['断线前', '甲一', '丙在线发的', '乙一', '甲二', '恢复后']
  for (const t of [jia.t, yi.t, bing]) {
    await until('收齐', async () => (await t.messages(conv)).filter((m) => m.seq && !m.local).length >= 7, 20_000)
    const list = await t.messages(conv)
    expect(list.map((m) => m.seq).sort()).toEqual([1, 2, 3, 4, 5, 6, 7]) // 第 1 条是建群
    expect(list.slice(1).map((m) => m.id)).toEqual(order)
    expect(list.slice(1).map((m) => (m.content as { text: string }).text)).toEqual(texts)
    expect(list.filter((m) => m.origin === 'p2p').map((m) => m.sender_id)).toEqual([ACCOUNTS.jia.id, ACCOUNTS.yi.id, ACCOUNTS.jia.id])
    expect(await t.engine.store.listPending()).toEqual([])
  }
  // 服务端存着的也是这几条
  const { items } = await bing.client.convs.history(conv, { limit: 50 })
  expect(items.map((m) => m.id).sort()).toEqual((await bing.messages(conv)).map((m) => m.id).sort())
})

it('停掉服务端再启动：30 秒后进入降级，直连收发；恢复后各自补传，每条只留一份，顺序、未读数都对', { timeout: 150_000 }, async () => {
  // 另起一个服务端，三台终端都连它；停的、再启动的都是它
  const port = await freePort()
  const boot = async (name: string): Promise<() => Promise<void>> => {
    const child = start('serve', name, { ...inject('serverEnv'), IM_HTTP_ADDR: `127.0.0.1:${port}` })
    opened.push(() => stop(child))
    await waitReady(port, { [name]: child })
    return () => stop(child)
  }
  const shutdown = await boot('serve-outage')
  const jia = await desktop('jia', '10.9.0.1', port)
  const yi = await desktop('yi', '10.9.0.2', port)
  const bing = await (await Terminal.browser(undefined, port)).ready('bing')
  opened.push(() => bing.close())
  const everyone = [jia.t, yi.t, bing]
  const conv = (await jia.t.client.convs.createGroup({ name: '停机演练群', user_ids: [ACCOUNTS.yi.id, ACCOUNTS.bing.id] })).id
  for (const t of everyone) await until('群出现在列表里', () => t.engine.getConversation(conv))
  // 谁都没有打开群：成员名单由直连自己取
  for (const [me, other] of [[jia, yi], [yi, jia]] as const) {
    await until('有证书、对方的地址和成员名单', async () => me.direct.trust.ready && me.direct.trust.peers.has(other.t.client.deviceId!) && (await me.direct.trust.membersOf(conv))?.items.length === 3, 20_000)
  }
  const before = await jia.t.sendText(conv, '停机前')
  for (const t of everyone) await t.received(conv, before)

  const stopped = Date.now()
  await shutdown()
  const early = await jia.t.sendText(conv, '刚停时发的') // 还没有降级，先排着
  for (const { t, direct } of [jia, yi]) await until('进入降级，能直连', () => t.client.state === 'degraded' && direct.active(), 45_000)
  expect(Date.now() - stopped).toBeGreaterThan(29_000)
  const got = (t: Terminal, id: string): Promise<StoredMessage> => until(`有消息 ${id}`, async () => (await t.messages(conv)).find((m) => m.id === id))
  expect(await got(yi.t, early)).toMatchObject({ sender_id: ACCOUNTS.jia.id, origin: 'p2p', p2p: { state: 'pending' } })
  const offline = [early]
  for (const [from, to, text] of [[yi, jia, '乙一'], [jia, yi, '甲一'], [jia, yi, '甲二'], [yi, jia, '乙二']] as const) {
    offline.push(await from.t.sendText(conv, text))
    await got(to.t, offline.at(-1)!)
  }
  const unread = async (t: Terminal): Promise<number> => {
    const c = await t.engine.getConversation(conv)
    return (c?.unread ?? 0) + (c?.unread_local ?? 0)
  }
  expect([await unread(jia.t), await unread(yi.t), await unread(bing)]).toEqual([2, 4, 1]) // 建群的系统消息不算未读

  await boot('serve-outage-again')
  for (const t of everyone) await until('重新连上', () => t.client.state === 'online', 60_000)
  const after = await jia.t.sendText(conv, '恢复后')
  const order = [before, ...offline, after]
  for (const t of everyone) {
    await until('收齐', async () => (await t.messages(conv)).filter((m) => m.seq && !m.local).length >= 8, 20_000)
    const list = await t.messages(conv)
    expect(list.map((m) => m.seq).sort()).toEqual([1, 2, 3, 4, 5, 6, 7, 8]) // 第 1 条是建群
    expect(list.slice(1).map((m) => m.id)).toEqual(order)
    expect(list.filter((m) => m.origin === 'p2p').map((m) => m.id)).toEqual(offline)
    expect(await t.engine.store.listPending()).toEqual([])
  }
  // 未读数：本机算的和服务端一致
  for (const [t, n] of [[jia.t, 2], [yi.t, 5], [bing, 7]] as const) {
    await until(`未读 ${n} 条`, async () => (await unread(t)) === n)
    expect((await t.client.convs.get(conv)).unread).toBe(n)
  }
  const { items } = await bing.client.convs.history(conv, { limit: 50 })
  expect(items.map((m) => m.id).sort()).toEqual((await bing.messages(conv)).map((m) => m.id).sort())
})
