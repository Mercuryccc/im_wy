import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { FakeServer, Terminal } from './test-terminal'

const DIRECT = 1
const GROUP = 2
const run = (ms = 0) => vi.advanceTimersByTimeAsync(ms)
const DATA = 'abcdefghij'
const SRC = 'C:\\资料\\现场照片.zip'
const file = { id: 0, name: '现场照片.zip', size: 10, mime: 'application/zip', sha256: 'c0'.repeat(32), path: SRC }

async function office(imagePath?: () => Promise<string>) {
  const server = new FakeServer([
    { id: DIRECT, type: 'direct', members: [{ id: 9 }, { id: 17 }] },
    { id: GROUP, type: 'group', members: [{ id: 9 }, { id: 17 }] },
    { id: 3, type: 'direct', members: [{ id: 9 }, { id: 21 }] },
  ])
  const [wang, zhang, chen] = [new Terminal(server, 9), new Terminal(server, 17), new Terminal(server, 21)]
  if (imagePath) (zhang.direct.files as unknown as { opts: { imagePath: unknown } }).opts.imagePath = imagePath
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
    await wang.direct.sendFile(DIRECT, 'file', { file })
    await run(300)
    const msg = await zhang.last(DIRECT)
    // 本机路径不会发给对方
    expect(JSON.stringify(msg)).not.toContain('资料')
    expect(atob(msg.p2p!.raw!)).not.toContain('C:')
    expect(zhang.link.offsets).toEqual([])

    zhang.link.cutAfter = 4
    expect(await zhang.direct.files.fetch(msg, 'D:\\收.zip')).toBe(true)
    await run()
    expect(zhang.direct.files.receiving(msg.id)).toMatchObject({ state: 'waiting', received: 4, size: 10 })
    zhang.link.cutAfter = Infinity
    wang.link.hello(zhang.link) // 之前就可达，不算刚发现：等 30 秒那一轮
    await run(30_000)
    expect(zhang.link.disk.get('D:\\收.zip')).toBe(DATA)
    expect(zhang.link.offsets).toEqual([0, 4])
    expect(zhang.direct.files.receiving(msg.id)).toBeUndefined()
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
    expect(zhang.direct.files.receiving((await zhang.last(DIRECT)).id)).toMatchObject({ state: 'failed', error: '文件内容校验不一致，请让对方重新发送' })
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
    expect(zhang.direct.files.receiving(msg.id)?.error).toBe('对方已移动或改动这个文件')
    expect(zhang.link.offsets).toHaveLength(1)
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
