/** 降级直连里靠时间先后才碰得到的情况：启动途中连上服务器、发到一半恢复、换过证书、补传只成了一部分等。 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { encodeHlc } from '../hlc'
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

/** 换一张证书，两边的地址表和名单不变。 */
function renewed(t: Terminal, serial: string): void {
  t.link.cert = { ...t.link.cert!, serial }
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

  it('上次降级没送达的，换过证书后用新证书重签再发', async () => {
    const { server, all, wang, zhang } = await office()
    zhang.link.up = false
    for (const t of all) t.down()
    await wang.sync.sendMessage(DIRECT, 'text', text('还没送到'))
    await run(300)
    const before = await wang.last(DIRECT)
    server.answers = false // 恢复了一下，没来得及补传又断了
    wang.back()
    await run(100)
    renewed(wang, 's2')
    wang.down()
    zhang.link.up = true
    await run(31_000)
    const after = await wang.last(DIRECT)
    expect(await zhang.last(DIRECT)).toMatchObject({ id: before.id, hlc: before.hlc, content: text('还没送到') })
    expect(after.p2p?.refused).toBeUndefined()
    expect(after.p2p?.raw).not.toBe(before.p2p?.raw)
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
    expect((await wang.sync.getConversation(DIRECT))?.unread).toBe(0)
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
