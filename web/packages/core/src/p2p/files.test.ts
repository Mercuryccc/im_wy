import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { StoredMessage } from '../store-adapter'
import type { DirectInbox } from './files'
import { DirectError } from './link'
import { decodeRaw } from './message'
import { FakeServer, Terminal } from './test-terminal'
import { uuid7 } from '../uuid7'

const DIRECT = 1
const GROUP = 2
const TRIO = 4
const run = (ms = 0) => vi.advanceTimersByTimeAsync(ms)
const DATA = 'abcdefghij'
const SRC = 'C:\\资料\\现场照片.zip'
const file = { id: 0, name: '现场照片.zip', size: 10, mime: 'application/zip', sha256: 'c0'.repeat(32), path: SRC }

async function office(imagePath?: (msg: StoredMessage) => Promise<string>, inbox?: DirectInbox) {
  const server = new FakeServer([
    { id: DIRECT, type: 'direct', members: [{ id: 9 }, { id: 17 }] },
    { id: GROUP, type: 'group', members: [{ id: 9 }, { id: 17 }] },
    { id: 3, type: 'direct', members: [{ id: 9 }, { id: 21 }] },
    { id: TRIO, type: 'group', members: [{ id: 9 }, { id: 17 }, { id: 21 }] },
  ])
  const [wang, zhang, chen] = [new Terminal(server, 9), new Terminal(server, 17), new Terminal(server, 21)]
  if (imagePath) Object.assign((zhang.direct.files as unknown as { opts: object }).opts, { imagePath, inbox })
  for (const t of [wang, zhang, chen]) await t.login()
  await run()
  for (const t of [wang, zhang, chen]) t.down()
  wang.link.disk.set(SRC, DATA)
  return { server, wang, zhang, chen }
}

beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(Date.UTC(2027, 0, 11, 6, 5))
})
afterEach(() => vi.useRealTimers())

describe('直连传文件', () => {
  it('点接收才取；对方断开时停住，上线后从断开的地方接着取', async () => {
    const { wang, zhang } = await office()
    await wang.direct.sendFile(DIRECT, 'file', { file: { ...file, sealed: true } })
    await run(300)
    const msg = await zhang.last(DIRECT)
    // 本机路径不会发给对方，是不是加密存放也不会
    expect(atob(msg.p2p!.raw!)).not.toContain('sealed')
    expect((await wang.last(DIRECT)).p2p?.sealed).toBe(true)
    expect(JSON.stringify(msg)).not.toContain('资料')
    expect(atob(msg.p2p!.raw!)).not.toContain('C:')
    expect(zhang.link.offsets).toEqual([])

    zhang.link.cutAfter = 4
    expect(await zhang.direct.files.fetch(msg, 'D:\\收.zip')).toBe(true)
    await run()
    expect(zhang.direct.files.receiving(msg.conv_id, msg.id)).toMatchObject({ state: 'waiting', received: 4, size: 10 })
    zhang.link.cutAfter = Infinity
    wang.link.hello(zhang.link) // 之前就可达，不算刚发现：等 30 秒那一轮
    await run(30_000)
    expect(zhang.link.disk.get('D:\\收.zip')).toBe(DATA)
    expect(zhang.link.offsets).toEqual([0, 4])
    expect(zhang.direct.files.receiving(msg.conv_id, msg.id)).toBeUndefined()
    expect((await zhang.last(DIRECT)).p2p).toMatchObject({ path: 'D:\\收.zip' })
  })

  it('收了一半重启：再点接收，存到原来的位置接着取', async () => {
    const { wang, zhang } = await office()
    await wang.direct.sendFile(DIRECT, 'file', { file })
    await run(300)
    zhang.link.cutAfter = 6
    await zhang.direct.files.fetch(await zhang.last(DIRECT), 'D:\\a.zip')
    await run()
    zhang.direct.files.leave()
    zhang.link.cutAfter = Infinity
    await zhang.direct.files.fetch(await zhang.last(DIRECT), 'D:\\b.zip')
    await run()
    expect(zhang.link.offsets).toEqual([0, 6])
    expect([zhang.link.disk.get('D:\\a.zip'), zhang.link.disk.has('D:\\b.zip')]).toEqual([DATA, false])
  })

  it('图片自动取；校验不一致重取一次，还不一致算失败', async () => {
    const { wang, zhang } = await office(async () => 'D:\\图.png')
    const image = { file: { ...file, name: '图.png', mime: 'image/png' }, width: 4, height: 3 }
    zhang.link.corrupt = 1
    await wang.direct.sendFile(DIRECT, 'image', image)
    await run(300)
    expect(zhang.link.disk.get('D:\\图.png')).toBe(DATA)
    zhang.link.disk.clear()
    zhang.link.corrupt = 2
    await wang.direct.sendFile(DIRECT, 'image', image)
    await run(300)
    expect(zhang.direct.files.receiving(DIRECT, (await zhang.last(DIRECT)).id)).toMatchObject({ state: 'failed', error: '文件内容校验不一致，请让对方重新发送' })
    expect(zhang.link.disk.size).toBe(0)
  })

  it('发送方的文件被移走：告诉用户原因，不一直重试', async () => {
    const { wang, zhang } = await office()
    await wang.direct.sendFile(DIRECT, 'file', { file })
    await run(300)
    wang.link.disk.clear()
    const msg = await zhang.last(DIRECT)
    await zhang.direct.files.fetch(msg, 'D:\\a.zip')
    await run(60_000)
    expect(zhang.direct.files.receiving(msg.conv_id, msg.id)?.error).toBe('对方已移动或改动这个文件')
    expect(zhang.link.offsets).toHaveLength(1)
  })

  it('写不进保存位置：说明原因，不反复重试；换个位置可以再收', async () => {
    const { wang, zhang } = await office()
    await wang.direct.sendFile(DIRECT, 'file', { file })
    await run(300)
    const fetchFile = zhang.link.fetchFile
    zhang.link.fetchFile = async () => {
      throw new DirectError('write_failed')
    }
    await zhang.direct.files.fetch(await zhang.last(DIRECT), 'E:\\满了.zip')
    await run(31_000)
    const msg = await zhang.last(DIRECT)
    expect(zhang.direct.files.receiving(msg.conv_id, msg.id)).toMatchObject({ state: 'failed', error: '写入本机失败，请检查磁盘空间和保存位置' })
    expect(msg.p2p?.saving).toBeUndefined()
    zhang.link.fetchFile = fetchFile
    await zhang.direct.files.fetch(msg, 'D:\\收.zip')
    await run()
    expect(zhang.link.disk.get('D:\\收.zip')).toBe(DATA)
  })

  it('写了一半写不进去：换位置就删掉原来那份，存回原处就接着收', async () => {
    const { wang, zhang } = await office()
    const { link, direct } = zhang
    const fetchFile = link.fetchFile
    for (const to of ['E:\\新.zip', 'd:\\满了.zip']) {
      await wang.direct.sendFile(DIRECT, 'file', { file })
      await run(300)
      link.cutAfter = 4
      link.offsets = []
      link.fetchFile = (...args) => fetchFile.apply(link, args).catch(() => Promise.reject(new DirectError('write_failed')))
      await direct.files.fetch(await zhang.last(DIRECT), 'D:\\满了.zip')
      await run()
      expect((await zhang.last(DIRECT)).p2p).toMatchObject({ saving: undefined, stale: 'D:\\满了.zip' })
      link.fetchFile = fetchFile
      link.cutAfter = Infinity
      const moved = to.startsWith('E')
      await direct.files.fetch(await zhang.last(DIRECT), moved ? to : 'D:\\满了.zip')
      await run()
      expect(link.offsets).toEqual([0, moved ? 0 : 4])
      expect([...link.disk.keys()].filter((k) => k.endsWith('.part'))).toEqual([])
    }
  })

  it('收了一半就恢复：消息存档后删掉没收完的部分', async () => {
    const { wang, zhang } = await office()
    await wang.direct.sendFile(DIRECT, 'file', { file })
    await run(300)
    zhang.link.cutAfter = 4
    await zhang.direct.files.fetch(await zhang.last(DIRECT), 'D:\\收.zip')
    await run()
    expect([...zhang.link.disk.keys()]).toEqual([expect.stringMatching(/^D:\\收\.zip\..+\.part$/)])
    zhang.back()
    await run(500)
    expect((await zhang.last(DIRECT)).p2p).toMatchObject({ state: 'archived', saving: undefined })
    expect(zhang.link.disk.size).toBe(0)
  })

  it('正在收的时候存了档：收得完就留下，断了就删掉', async () => {
    for (const cut of [Infinity, 4]) {
      const { wang, zhang } = await office()
      await wang.direct.sendFile(DIRECT, 'file', { file })
      await run(300)
      const fetchFile = zhang.link.fetchFile
      zhang.link.cutAfter = cut
      zhang.link.fetchFile = async (...args) => {
        await new Promise((r) => setTimeout(r, 1_000))
        return fetchFile.apply(zhang.link, args)
      }
      await zhang.direct.files.fetch(await zhang.last(DIRECT), 'D:\\收.zip')
      zhang.back()
      await run(2_000)
      const msg = await zhang.last(DIRECT)
      expect(msg.p2p?.state).toBe('archived')
      expect([...zhang.link.disk.keys()]).toEqual(cut === 4 ? [] : ['D:\\收.zip'])
      expect(zhang.direct.files.receiving(msg.conv_id, msg.id)).toBeUndefined()
    }
  })

  it('对方一时处理不了（busy）：不算失败，30 秒后接着取', async () => {
    const { wang, zhang } = await office()
    await wang.direct.sendFile(DIRECT, 'file', { file })
    await run(300)
    const fetchFile = zhang.link.fetchFile
    zhang.link.fetchFile = async () => {
      throw new DirectError('busy')
    }
    const msg = await zhang.last(DIRECT)
    await zhang.direct.files.fetch(msg, 'D:\\收.zip')
    await run()
    expect(zhang.direct.files.receiving(msg.conv_id, msg.id)).toMatchObject({ state: 'waiting' })
    zhang.link.fetchFile = fetchFile
    await run(30_000)
    expect(zhang.link.disk.get('D:\\收.zip')).toBe(DATA)
  })

  it('发送方先恢复、消息已存档：还在降级的人照样取得到文件', async () => {
    const { server, wang, zhang } = await office()
    ;(wang.direct.resync as unknown as { opts: { upload: unknown } }).opts.upload = async () => 88
    await wang.direct.sendFile(DIRECT, 'file', { file })
    await run(300)
    wang.back()
    await run(3_000)
    expect(server.list(DIRECT)).toMatchObject([{ content: { file: { id: 88 } } }])
    expect((await wang.last(DIRECT)).p2p?.state).toBe('archived')
    await zhang.direct.files.fetch(await zhang.last(DIRECT), 'D:\\收.zip')
    await run()
    expect(zhang.link.disk.get('D:\\收.zip')).toBe(DATA)
  })

  it('两个同名文件存到同一个位置：后一个换名，内容不混在一起', async () => {
    const { wang, zhang } = await office()
    await wang.direct.sendFile(DIRECT, 'file', { file })
    await wang.direct.sendFile(DIRECT, 'file', { file })
    await run(300)
    zhang.link.cutAfter = 4
    const [a, b] = await zhang.sync.listMessages(DIRECT)
    await Promise.all([zhang.direct.files.fetch(a!, 'D:\\周.报\\周报.zip'), zhang.direct.files.fetch(b!, 'd:\\周.报\\周报.zip')])
    await run()
    zhang.link.cutAfter = Infinity
    await run(30_000)
    expect((await zhang.sync.listMessages(DIRECT)).map((m) => m.p2p?.path)).toEqual(['D:\\周.报\\周报.zip', 'd:\\周.报\\周报 (2).zip'])
    expect([...zhang.link.disk.values()]).toEqual([DATA, DATA])
  })

  it('图片没收完就重启：重新进入降级时自动接着收', async () => {
    const { wang, zhang } = await office(async () => 'C:\\im\\1.png')
    wang.link.disk.set(SRC, DATA)
    zhang.link.cutAfter = 4
    await wang.direct.sendFile(DIRECT, 'image', { file, width: 4, height: 3 })
    await run(300)
    zhang.direct.files.leave() // 相当于重启：任务只在内存里
    zhang.server.answers = false
    zhang.back()
    zhang.down()
    zhang.link.cutAfter = Infinity
    await run(1_000)
    expect((await zhang.last(DIRECT)).p2p?.path).toBe('C:\\im\\1.png')
  })

  it('不在会话里的人、转手问别人要，都取不到', async () => {
    const { server, wang, zhang, chen } = await office()
    const id = await wang.direct.sendFile(GROUP, 'file', { file })
    await run(300)
    const ask = (who: Terminal, from: Terminal, convId = GROUP) =>
      who.link
        .fetchFile(who.direct.reach.target(server.net.peer(from.userId, from.deviceId)), { conv_id: convId, msg_id: id!, size: 10, sha256: file.sha256, path: 'D:\\x' }, () => undefined)
        .then(() => 'ok', (e: { code?: string }) => e.code)
    expect(await ask(chen, wang)).toBe('not_found')
    expect(await ask(chen, wang, 3)).toBe('not_found')
    expect(await ask(zhang, wang)).toBe('ok')
    expect(await ask(wang, zhang)).toBe('not_found')
  })

  it('接收方先补传（没有文件）：发送方恢复后带着文件再交一次，消息补上文件', async () => {
    const { server, wang, zhang } = await office()
    const id = await wang.direct.sendFile(DIRECT, 'file', { file })
    await run(300)
    zhang.back()
    await run(500)
    expect(server.list(DIRECT)[0]!.content).toMatchObject({ file: { id: 0 } })
    ;(wang.direct.resync as unknown as { opts: { upload: unknown } }).opts.upload = async () => 88
    wang.back()
    await run(500)
    expect(server.list(DIRECT)).toHaveLength(1)
    expect(server.list(DIRECT)[0]!.content).toMatchObject({ file: { id: 88 } })
    expect(await wang.last(DIRECT)).toMatchObject({ id, content: { file: { id: 88 } }, p2p: { state: 'archived', path: SRC } })
  })
})

describe('取文件的先后', () => {
  it('一台终端一直不给：别人的图片、点了接收的文件不用等它；它恢复以后也能收完', async () => {
    const { wang, zhang, chen } = await office(async (msg) => `D:\\收件\\${msg.id}-${msg.conv_id}.png`)
    const image = { file: { ...file, name: '图.png', mime: 'image/png' }, width: 4, height: 3 }
    chen.link.disk.set(SRC, DATA)
    const fetchFile = zhang.link.fetchFile
    let silent = true
    let [now, most] = [0, 0]
    zhang.link.fetchFile = async (from, ...args) => {
      if (!silent || from.device_id !== wang.link.self.device_id) return fetchFile.call(zhang.link, from, ...args)
      most = Math.max(most, ++now)
      await new Promise((r) => setTimeout(r, 15_000))
      now -= 1
      throw new Error('没有回应')
    }
    for (let i = 0; i < 12; i++) await wang.direct.sendFile(DIRECT, 'image', image)
    await run(300)
    const got = async (convId: number) => (await zhang.sync.listMessages(convId)).filter((m) => m.p2p?.path).length
    await run(5 * 60_000)
    await chen.direct.sendFile(TRIO, 'image', image)
    await chen.direct.sendFile(TRIO, 'file', { file })
    await run(300)
    await zhang.direct.files.fetch(await zhang.last(TRIO), 'D:\\收.zip')
    await run(20_000)
    expect([await got(TRIO), await got(DIRECT), most]).toEqual([2, 0, 2])
    silent = false
    await run(11 * 60_000)
    expect(await got(DIRECT)).toBe(12)
  })

  it('两台终端慢慢给、占满了名额：用户点了接收的马上收；还在排队的自动图片点了也先收', async () => {
    const { wang, zhang, chen } = await office(async (msg) => `D:\\收件\\${msg.id}-${msg.conv_id}.png`)
    const image = { file: { ...file, name: '图.png', mime: 'image/png' }, width: 4, height: 3 }
    chen.link.disk.set(SRC, DATA)
    const fetchFile = zhang.link.fetchFile
    let [now, most] = [0, 0]
    zhang.link.fetchFile = async (from, f, ...rest) => {
      most = Math.max(most, ++now)
      if (f.path.endsWith('.png')) await new Promise((r) => setTimeout(r, 15 * 60_000))
      return fetchFile.call(zhang.link, from, f, ...rest).finally(() => (now -= 1))
    }
    for (let i = 0; i < 4; i++) for (const t of [wang, chen]) await t.direct.sendFile(TRIO, 'image', image)
    await run(300)
    const files = zhang.direct.files
    const running = async () => (await zhang.sync.listMessages(TRIO)).filter((m) => files.receiving(TRIO, m.id)?.state === 'running').length
    expect(await running()).toBe(3)
    await chen.direct.sendFile(TRIO, 'file', { file })
    await run(300)
    await files.fetch(await zhang.last(TRIO), 'D:\\收.zip')
    await run(300)
    expect(zhang.link.disk.get('D:\\收.zip')).toBe(DATA)
    // 一台占了两个，另一台占了一个：点后一台的
    const of = async (state: string) => (await zhang.sync.listMessages(TRIO)).filter((m) => files.receiving(TRIO, m.id)?.state === state)
    const one = [9, 21].map(async (id) => ((await of('running')).filter((m) => m.sender_id === id).length === 1 ? id : 0))
    const sender = Math.max(...(await Promise.all(one)))
    const queued = (await of('waiting')).filter((m) => m.sender_id === sender)
    await files.fetchImage(queued[0]!)
    expect([files.receiving(TRIO, queued[0]!.id)?.state, await running()]).toEqual(['running', 4])
    await files.fetchImage(queued[1]!) // 多出来的只有一个
    expect([await running(), most]).toEqual([4, 4])
  })

  it('断了又断：每次都收到一些的 30 秒后接着收，一点没收到的越等越久', async () => {
    for (const [cut, done] of [[2, true], [0, false]] as const) {
      const { wang, zhang } = await office()
      await wang.direct.sendFile(DIRECT, 'file', { file: { ...file, size: 20 } })
      wang.link.disk.set(SRC, DATA + DATA)
      await run(300)
      zhang.link.cutAfter = cut
      const hello = setInterval(() => wang.link.hello(zhang.link), 20_000)
      await zhang.direct.files.fetch(await zhang.last(DIRECT), 'D:\\收.zip')
      await run(5 * 60_000 + 1_000)
      clearInterval(hello)
      expect([zhang.link.disk.has('D:\\收.zip'), zhang.link.offsets.length]).toEqual([done, done ? 10 : 4])
    }
  })
})

describe('收不成时连着点接收', () => {
  it.each(['busy', '断开'])('%s：每点一次只多试一次，对方恢复后 30 秒内自动收到', async (how) => {
    const { wang, zhang } = await office(async () => 'D:\\图.png')
    const { link, direct } = zhang
    const fetchFile = link.fetchFile
    let tried = 0
    link.fetchFile = async () => {
      tried++
      throw how === 'busy' ? new DirectError('busy') : new Error('连接断开')
    }
    const hello = setInterval(() => wang.link.hello(link), 20_000)
    await wang.direct.sendFile(DIRECT, 'image', { file: { ...file, name: '图.png', mime: 'image/png' }, width: 4, height: 3 })
    await run(300)
    const msg = await zhang.last(DIRECT)
    for (let i = 0; i < 5; i++) {
      await run(1000)
      await direct.files.fetchImage(msg)
    }
    await run()
    expect(tried).toBe(6)
    link.fetchFile = fetchFile
    await run(30_000)
    clearInterval(hello)
    expect(link.disk.get('D:\\图.png')).toBe(DATA)
  })
})

describe('自动收图片的上限', () => {
  const MB = 1024 * 1024
  const inboxPath = async (msg: StoredMessage) => `D:\\收件\\${msg.id}-${msg.conv_id}.png`
  const image = (size = 10) => ({ file: { ...file, name: '图.png', mime: 'image/png', size }, width: 4, height: 3 })
  const saved = (t: Terminal) => [...t.link.disk.keys()].filter((p) => p.startsWith('D:\\收件'))
  /** 假的取文件：不管多大都马上存好，只记下存了哪些。 */
  const instant = (t: Terminal) => {
    t.link.fetchFile = async (_, f) => (t.link.disk.set(f.path, DATA), f.path)
  }

  it('同一个人连发 300 张：全部收到消息，自动存 100 张，其余的点了接收才存；一小时后又能自动存', async () => {
    const { wang, zhang } = await office(inboxPath)
    for (let i = 0; i < 300; i++) {
      await wang.direct.sendFile(DIRECT, 'image', image())
      await run(100)
    }
    await run(1_000)
    const list = await zhang.store.listPending()
    expect([list.length, saved(zhang).length]).toEqual([300, 100])
    // 重新进入降级也不会再自动收
    zhang.set('reconnecting')
    zhang.set('degraded')
    await run(300)
    expect(saved(zhang)).toHaveLength(100)
    expect(await zhang.direct.files.fetchImage(list.find((m) => !m.p2p?.path)!)).toBe(true)
    await run()
    expect(saved(zhang)).toHaveLength(101)

    await run(3_600_000)
    await wang.direct.sendFile(DIRECT, 'image', image())
    await run(300)
    expect(saved(zhang)).toContain(await inboxPath(await zhang.last(DIRECT)))
  })

  it('同一个人一小时内超过 300 MB 的不自动存，小的还能存', async () => {
    const { wang, zhang } = await office(inboxPath)
    instant(zhang)
    for (const size of [...Array<number>(11).fill(29 * MB), 5 * MB]) await wang.direct.sendFile(DIRECT, 'image', image(size))
    await run(300)
    const got = (await zhang.sync.listMessages(DIRECT)).map((m) => !!m.p2p?.path)
    expect(got).toEqual([...Array<boolean>(10).fill(true), false, true])
  })

  it('收件目录满 2 GB、磁盘剩余不到 5 GB、查不出来：不自动存，点了接收照样存', async () => {
    const room = { used: 2048 * MB - 5, free: 100 * 1024 * MB }
    const query = vi.fn(async () => room)
    const { wang, zhang } = await office(inboxPath, { room: query, remove: async () => true })
    const error = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    const next = async () => {
      await wang.direct.sendFile(DIRECT, 'image', image())
      await run(300)
      return zhang.last(DIRECT)
    }
    const full = await next()
    expect([full.p2p?.path, zhang.direct.files.receiving(full.conv_id, full.id)]).toEqual([undefined, undefined])
    Object.assign(room, { used: 0, free: 5120 * MB })
    expect((await next()).p2p?.path).toBeUndefined()
    query.mockRejectedValueOnce(new Error('查不到'))
    expect((await next()).p2p?.path).toBeUndefined()
    expect(error).toHaveBeenCalledOnce()

    expect(await zhang.direct.files.fetchImage(full)).toBe(true)
    await run()
    expect(saved(zhang)).toEqual([await inboxPath(full)])
    room.free = 6000 * MB
    expect((await next()).p2p?.path).toBeDefined()
  })

  it('两个会话里编号相同的图片各存各的；一条被拒，另一条的还在。以前存成同一个文件的也不删', async () => {
    for (const old of [false, true]) {
      const path = async (msg: StoredMessage) => (old ? `D:\\收件\\${msg.id}.png` : inboxPath(msg))
      const { server, wang, zhang } = await office(path, { room: async () => ({ used: 0, free: 100 * 1024 * MB }), remove: async (p) => zhang.link.disk.delete(p) })
      await wang.direct.sendFile(DIRECT, 'image', image())
      await run(300)
      const first = await zhang.last(DIRECT)
      // 同一个编号又发到群里
      await wang.direct.send({ msgId: first.id, convId: GROUP, kind: 'image', content: (await wang.last(DIRECT)).content, hlc: first.hlc })
      await wang.sync.patchMessage(GROUP, first.id, (m) => ({ ...m, p2p: { ...m.p2p!, path: SRC, sha256: file.sha256 } }))
      await run(60_000)
      const second = await zhang.last(GROUP)
      expect([first.p2p?.path, second.p2p?.path]).toEqual([await path(first), await path(second)])
      server.judge = (item) => (decodeRaw(item.raw)!.conv_id === GROUP ? { reason: 'cert_unknown' } : undefined)
      zhang.back()
      await run(1_000)
      expect((await zhang.last(GROUP)).p2p).toMatchObject({ state: 'rejected', path: undefined })
      expect(saved(zhang)).toEqual([await path(first)])
    }
  })

  it('还在排队没收完的也算进收件目录', async () => {
    const { wang, zhang } = await office(inboxPath, { room: async () => ({ used: 2048 * MB - 25, free: 100 * 1024 * MB }), remove: async () => true })
    zhang.link.fetchFile = () => new Promise(() => undefined)
    for (let i = 0; i < 4; i++) await wang.direct.sendFile(DIRECT, 'image', image())
    await run(300)
    expect((await zhang.sync.listMessages(DIRECT)).map((m) => !!zhang.direct.files.receiving(m.conv_id, m.id))).toEqual([true, true, false, false])
  })

  it('服务端不给存档：自动收下的图片删掉，另选位置保存的、自己发的不动', async () => {
    const removed: string[] = []
    const { server, wang, zhang } = await office(inboxPath, {
      room: async () => ({ used: 0, free: 100 * 1024 * MB }),
      remove: async (path) => path.startsWith('D:\\收件') && (removed.push(path), zhang.link.disk.delete(path)),
    })
    await wang.direct.sendFile(DIRECT, 'image', image())
    await wang.direct.sendFile(DIRECT, 'file', { file })
    await run(300)
    const [auto, mine] = await zhang.sync.listMessages(DIRECT)
    await zhang.direct.files.fetch(mine!, 'D:\\收.zip')
    await zhang.direct.sendFile(DIRECT, 'image', { ...image(), file: { ...image().file, path: SRC } })
    await run(300)
    expect(saved(zhang)).toHaveLength(1)
    server.judge = () => ({ reason: 'cert_unknown' })
    zhang.back()
    await run(1_000)
    expect((await zhang.sync.listMessages(DIRECT)).map((m) => [m.p2p?.state, m.p2p?.path])).toEqual([['rejected', undefined], ['rejected', 'D:\\收.zip'], ['rejected', SRC]])
    expect(removed).toEqual([await inboxPath(auto!)])
    expect([...zhang.link.disk.keys()]).toEqual(['D:\\收.zip'])
  })

  it('正在收的时候服务端不给存档：收完就删，断了也不再接着收', async () => {
    for (const cut of [Infinity, 4]) {
      const { server, wang, zhang } = await office(inboxPath, { room: async () => ({ used: 0, free: 100 * 1024 * MB }), remove: async (path) => zhang.link.disk.delete(path) })
      const fetchFile = zhang.link.fetchFile
      zhang.link.cutAfter = cut
      zhang.link.fetchFile = async (...args) => {
        await new Promise((r) => setTimeout(r, 1_000))
        return fetchFile.apply(zhang.link, args)
      }
      await wang.direct.sendFile(DIRECT, 'image', image())
      await run(300)
      server.judge = () => ({ reason: 'cert_unknown' })
      zhang.back()
      await run(2_000)
      const msg = await zhang.last(DIRECT)
      expect([msg.p2p?.state, msg.p2p?.path, zhang.direct.files.receiving(msg.conv_id, msg.id)]).toEqual(['rejected', undefined, undefined])
      expect(zhang.link.disk.size).toBe(0)
    }
  })

  it('只是消息编号被占用：自动收下的图片留着，正在收的收完也留着', async () => {
    const removed: string[] = []
    const { server, wang, zhang } = await office(inboxPath, { room: async () => ({ used: 0, free: 100 * 1024 * MB }), remove: async (path) => (removed.push(path), true) })
    const fetchFile = zhang.link.fetchFile
    await wang.direct.sendFile(DIRECT, 'image', image())
    await run(300)
    zhang.link.fetchFile = async (...args) => {
      await new Promise((r) => setTimeout(r, 1_000))
      return fetchFile.apply(zhang.link, args)
    }
    await wang.direct.sendFile(DIRECT, 'image', image())
    await run(300)
    const [done, running] = await zhang.sync.listMessages(DIRECT)
    // 后一条的编号在同一个会话里被占用：本机这条换到新的编号上
    server.add({ conv_id: DIRECT, id: running!.id, sender_kind: 'user', sender_id: 17, kind: 'text', content: { text: '占编号的' }, hlc: running!.hlc, origin: 'online' })
    server.judge = () => ({ reason: 'id_conflict' })
    zhang.back()
    await run(3_000)
    const mine = (await zhang.sync.listMessages(DIRECT)).filter((m) => m.kind === 'image')
    expect(mine.map((m) => [m.p2p?.state, m.p2p?.reason, m.p2p?.path])).toEqual([done!, running!].map((m) => ['rejected', 'id_conflict', `D:\\收件\\${m.id}-${DIRECT}.png`]))
    expect(mine.every((m) => m.p2p?.raw && !zhang.direct.files.receiving(m.conv_id, m.id))).toBe(true)
    expect([removed, saved(zhang).length]).toEqual([[], 2])
  })

  it('发送方换了消息编号：还在降级的人用原来的编号照样取得到文件', async () => {
    const { server, wang, zhang } = await office()
    ;(wang.direct.resync as unknown as { opts: { upload: unknown } }).opts.upload = async () => 88
    const id = (await wang.direct.sendFile(DIRECT, 'file', { file }))!
    await run(300)
    server.add({ conv_id: 3, id, sender_kind: 'user', sender_id: 21, kind: 'text', content: { text: '占编号的' }, hlc: (await wang.last(DIRECT)).hlc, origin: 'online' })
    wang.back()
    await run(3_000)
    expect(server.list(DIRECT)).toMatchObject([{ content: { file: { id: 88 } } }])
    expect(server.list(DIRECT)[0]!.id).not.toBe(id)
    await zhang.direct.files.fetch(await zhang.last(DIRECT), 'D:\\收.zip')
    await run()
    expect(zhang.link.disk.get('D:\\收.zip')).toBe(DATA)
    // 重启以后也认得；会话外的人、乱填的编号来取，不去读整个会话
    const again = wang.restart()
    await again.login()
    await run(1_000)
    const list = vi.spyOn(again.store, 'listMessages')
    const from = { user_id: 17, device_id: 'dv_17' }
    const ask = (msg_id: string, who = from) => (again.link as unknown as { fileHandler: (f: unknown, c: number, m: string) => Promise<unknown> }).fileHandler(who, DIRECT, msg_id)
    expect(await ask(id)).toMatchObject({ path: SRC })
    const get = vi.spyOn(again.store, 'getMessage')
    await expect(ask(id, { user_id: 21, device_id: 'dv_21' })).rejects.toThrow()
    expect(get).not.toHaveBeenCalled()
    for (let i = 0; i < 20; i++) await expect(ask(uuid7())).rejects.toThrow()
    expect(list).not.toHaveBeenCalled()
  })

  it('收了一半时编号被占用：没收完的部分删得掉；正在收的收完以后留着；发送者换了编号的那条接过去', async () => {
    for (const how of ['一半', '正在收'] as const) {
      const { server, wang, zhang } = await office()
      ;(wang.direct.resync as unknown as { opts: { upload: unknown } }).opts.upload = async () => 88
      const id = (await wang.direct.sendFile(DIRECT, 'file', { file }))!
      await run(300)
      const fetchFile = zhang.link.fetchFile
      if (how === '一半') zhang.link.cutAfter = 4
      else {
        zhang.link.fetchFile = async (...args) => {
          await new Promise((r) => setTimeout(r, 5_000))
          return fetchFile.apply(zhang.link, args)
        }
      }
      await zhang.direct.files.fetch(await zhang.last(DIRECT), 'D:\\收.zip')
      await run()
      server.add({ conv_id: DIRECT, id, sender_kind: 'user', sender_id: 17, kind: 'text', content: { text: '占编号的' }, hlc: (await wang.last(DIRECT)).hlc, origin: 'online' })
      zhang.back()
      await run(1_000)
      wang.back()
      await run(6_000)
      const files = (await zhang.sync.listMessages(DIRECT)).filter((m) => m.kind === 'file')
      expect(files).toMatchObject([{ seq: 2, content: { file: { id: 88 } }, p2p: { state: 'archived' } }])
      expect([files[0]!.p2p!.path, [...zhang.link.disk.keys()]]).toEqual(how === '一半' ? [undefined, []] : ['D:\\收.zip', ['D:\\收.zip']])
      expect(zhang.direct.files.receiving(DIRECT, files[0]!.id)).toBeUndefined()
    }
  })
})
