import { createHash, randomBytes } from 'node:crypto'
import { crc32, deflateSync } from 'node:zlib'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import type { FileContent } from '@im/protocol'
import { blobSource, DownloadManager, recordEntries, recordView, UploadManager, uuid7, type UploadSource, type UploadTask } from '../src/index'
import { ACCOUNTS, failure, Terminal, until } from './harness'

const CHUNK = 8 * 1024 * 1024
const sha256 = (b: Uint8Array): string => createHash('sha256').update(b).digest('hex')
const source = (b: Uint8Array<ArrayBuffer>, name: string): UploadSource => blobSource(new Blob([b]), name)
const uploads = (t: Terminal): UploadManager => new UploadManager({ api: t.client.files })
/** 传成功的分块序号，按完成顺序。 */
const chunksSent = (t: Terminal): number[] =>
  t.requests.filter((r) => r.method === 'PUT' && r.path.includes('/chunks/') && r.status < 300).map((r) => Number(r.path.split('/').at(-1)))

/** 等上传结束；失败时报出原因。 */
async function finished(task: UploadTask): Promise<NonNullable<UploadTask['snapshot']['file']>> {
  await until('上传结束', () => task.phase === 'done' || task.phase === 'failed', 25_000)
  expect(task.snapshot.error).toBeUndefined()
  return task.snapshot.file!
}

/** 像应用一样下载：先申请票据，再用票据地址直接取。 */
async function download(t: Terminal, fileId: number): Promise<{ url: string; res: Response; body: Buffer }> {
  const { url } = await t.client.files.downloadTicket(fileId)
  const res = await t.fetch(url)
  return { url, res, body: Buffer.from(await res.arrayBuffer()) }
}

/** 桌面端的下载：临时文件写在内存里。 */
function desktopDownload(t: Terminal) {
  let part = Buffer.alloc(0)
  const saved: Buffer[] = []
  const hooks = { written: (_size: number): void | Promise<void> => undefined }
  const mgr = new DownloadManager({
    api: t.client.files,
    segment: 1024 * 1024,
    sleep: async () => undefined,
    sink: {
      target: async () => null,
      open: async () => part.length,
      write: async (_path, _sha, offset, data) => {
        part = Buffer.concat([part.subarray(0, offset), Buffer.from(data)])
        await hooks.written(part.length)
      },
      finish: async (path, sha, size) => (part.length === size && sha256(part) === sha && saved.push(part) ? path : null),
      discard: async () => void (part = Buffer.alloc(0)),
    },
  })
  const state = { phase: '', received: 0, error: undefined as unknown }
  mgr.onChange((s) => Object.assign(state, { phase: s.phase, received: s.received, error: s.error }))
  const phase = (p: string) => until(`下载到 ${p}`, () => state.phase === p, 25_000)
  return { mgr, hooks, state, saved, phase, left: () => part.length }
}

/** 渐变色 PNG（RGB，不带滤波）。 */
function png(width: number, height: number): Buffer<ArrayBuffer> {
  const chunk = (type: string, data: Buffer): Buffer => {
    const body = Buffer.concat([Buffer.from(type), data])
    const out = Buffer.alloc(body.length + 8)
    out.writeUInt32BE(data.length, 0)
    body.copy(out, 4)
    out.writeUInt32BE(crc32(body), body.length + 4)
    return out
  }
  const head = Buffer.alloc(13)
  head.writeUInt32BE(width, 0)
  head.writeUInt32BE(height, 4)
  head.set([8, 2, 0, 0, 0], 8)
  const raw = Buffer.alloc(height * (1 + width * 3))
  for (let y = 0; y < height; y++) for (let x = 0; x < width; x++) raw.set([x & 255, y & 255, 128], y * (1 + width * 3) + 1 + x * 3)
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    chunk('IHDR', head),
    chunk('IDAT', deflateSync(raw)),
    chunk('IEND', Buffer.alloc(0)),
  ])
}

/** JPEG 的宽高（SOF0 / SOF2 段）。 */
function jpegSize(b: Buffer): { width: number; height: number } {
  expect(b.readUInt16BE(0)).toBe(0xffd8)
  for (let i = 2; i < b.length; i += 2 + b.readUInt16BE(i + 2)) {
    if (b[i + 1] === 0xc0 || b[i + 1] === 0xc2) return { height: b.readUInt16BE(i + 5), width: b.readUInt16BE(i + 7) }
  }
  throw new Error('不是 JPEG')
}

let jia: Terminal
let yi: Terminal
let bing: Terminal
/** 甲、乙所在的群，每个用例新建（同一批账号的单聊只有一个，用例之间会互相影响）；丙不在里面。 */
let conv = 0
beforeEach(async () => {
  jia = await (await Terminal.browser()).ready('jia')
  yi = await (await Terminal.browser()).ready('yi')
  bing = await (await Terminal.browser()).ready('bing')
  conv = (await jia.client.convs.createGroup({ name: '文件测试群', user_ids: [ACCOUNTS.yi.id] })).id
  await until('群出现在列表里', () => jia.engine.getConversation(conv))
})
afterEach(async () => {
  for (const t of [jia, yi, bing]) await t.close()
})

describe('分块上传', () => {
  it.each(['同一个页面恢复网络后接着传', '刷新页面后重新选同一个文件'])('传到一半断网：%s，只传缺的块，内容不变', async (how) => {
    const data = randomBytes(4 * CHUNK + 12_345)
    const file = source(data, '联调测试 大文件.bin')
    let mgr = uploads(jia)
    // 开始传第 4 块时断网：前三块并发，这时至少已经传完一块
    let cut = false
    let task: UploadTask | undefined = undefined
    const cutting: UploadSource = {
      ...file,
      slice: (start, end) => {
        if (!cut && task?.phase === 'uploading' && start === 3 * CHUNK) {
          cut = true
          jia.link.cut()
        }
        return file.slice(start, end)
      },
    }
    task = mgr.add(cutting, { purpose: 'chat', conv_id: conv })
    await until('停在网络中断', () => task!.phase === 'interrupted', 25_000)
    const first = chunksSent(jia)
    expect(first.length).toBeGreaterThan(0)

    jia.link.restore()
    if (how.startsWith('同一个页面')) mgr.networkRestored()
    else {
      mgr = uploads(jia)
      task = mgr.add(file, { purpose: 'chat', conv_id: conv })
    }
    const info = await finished(task)
    const second = chunksSent(jia).slice(first.length)
    expect(task.snapshot.resumedFrom).toBeGreaterThan(0)
    expect(second.length).toBeLessThan(5)
    expect(second.filter((i) => first.includes(i))).toEqual([]) // 传过的不再传
    expect(info).toMatchObject({ name: '联调测试 大文件.bin', size: data.length, sha256: sha256(data) })
    expect(sha256((await download(jia, info.id)).body)).toBe(sha256(data))
  })

  it('发给对方：对方凭票据下载，内容一致；票据只能用一次；不在会话里的人找不到；撤回后不能再下载', async () => {
    const data = randomBytes(CHUNK + 777)
    const info = await finished(uploads(jia).add(source(data, '会议纪要.bin'), { purpose: 'chat', conv_id: conv }))
    const msgId = await jia.engine.sendMessage(conv, 'file', { file: { id: info.id } })
    const { file } = (await yi.received(conv, msgId)).content as FileContent
    expect(file).toMatchObject({ name: '会议纪要.bin', size: data.length })

    const got = await download(yi, file.id)
    expect(got.res.status).toBe(200)
    expect(decodeURIComponent(got.res.headers.get('content-disposition') ?? '')).toContain('会议纪要.bin')
    expect(sha256(got.body)).toBe(sha256(data))
    const again = await yi.fetch(got.url)
    expect(again.status).toBe(403)
    expect(await again.json()).toMatchObject({ err: { code: 'download_ticket_invalid' } })

    expect(await failure(bing.client.files.info(file.id))).toMatchObject({ status: 404, code: 'not_found' })
    expect(await failure(bing.client.files.downloadTicket(file.id))).toMatchObject({ status: 404, code: 'not_found' })

    await jia.engine.recallMessage(conv, msgId)
    expect(await failure(yi.client.files.downloadTicket(file.id))).toMatchObject({ status: 410, code: 'file_gone', details: { reason: 'recalled' } })
    expect(await failure(bing.client.files.downloadTicket(file.id))).toMatchObject({ status: 404, code: 'not_found' })
  })

  it('桌面端下载：断网后从断开的地方接着下，内容一致；不是同一份内容时不给一段；下到一半撤回就停下', async () => {
    const MB = 1024 * 1024
    const data = randomBytes(5 * MB + 321)
    const info = await finished(uploads(jia).add(source(data, '镜像.bin'), { purpose: 'chat', conv_id: conv }))
    const msgId = await jia.engine.sendMessage(conv, 'file', { file: { id: info.id } })
    await yi.received(conv, msgId)
    const parts = (): number => yi.requests.filter((r) => r.path.endsWith(`/files/${info.id}/download`) && r.status === 206).length

    const d = desktopDownload(yi)
    d.hooks.written = (size) => void (size === 2 * MB && yi.link.cut())
    d.mgr.add(info, 'a.bin')
    await d.phase('interrupted')
    expect(d.state.received).toBe(2 * MB)
    expect(d.saved).toEqual([])
    d.hooks.written = () => undefined
    yi.link.restore()
    d.mgr.networkRestored()
    await d.phase('done')
    expect(sha256(d.saved[0]!)).toBe(sha256(data))
    expect(parts()).toBe(6) // 前两段没有重取

    expect(await yi.client.files.downloadPart(info.id, 0, 10, '0'.repeat(64))).toBeUndefined()

    const e = desktopDownload(yi)
    e.hooks.written = async (size) => {
      if (size === MB) await jia.engine.recallMessage(conv, msgId)
    }
    e.mgr.add(info, 'b.bin')
    await e.phase('failed')
    expect(e.state.error).toMatchObject({ code: 'file_gone' })
    expect([e.saved.length, e.left()]).toEqual([0, 0])
  })

  it('秒传：别人传过相同内容时一块都不用传；应答不对时改为普通上传', async () => {
    const data = randomBytes(CHUNK + 4321)
    await finished(uploads(jia).add(source(data, '原件.bin'), { purpose: 'chat', conv_id: conv }))

    const task = uploads(yi).add(source(data, '同一份.bin'), { purpose: 'chat', conv_id: conv })
    const info = await finished(task)
    expect(task.snapshot.instant).toBe(true)
    expect(chunksSent(yi)).toEqual([])
    expect(info).toMatchObject({ name: '同一份.bin', sha256: sha256(data) })
    expect(sha256((await download(yi, info.id)).body)).toBe(sha256(data))

    // 丙只知道校验值、没有内容
    const group = await jia.client.convs.createGroup({ name: '秒传测试群', user_ids: [ACCOUNTS.yi.id, ACCOUNTS.bing.id] })
    const target = { purpose: 'chat', conv_id: group.id } as const
    const session = await bing.client.files.createUpload({ name: '猜的.bin', size: data.length, sha256: sha256(data), ...target })
    expect(session.status).toBe('challenge')
    expect(await failure(bing.client.files.proof(session.upload_id, '0'.repeat(64)))).toMatchObject({ status: 400, code: 'upload_proof_failed' })
    expect((await bing.client.files.getUpload(session.upload_id)).status).toBe('uploading')
    // 有内容的话照常传完
    const normal = uploads(bing).add(source(data, '猜的.bin'), target)
    await finished(normal)
    expect(normal.snapshot.instant).toBe(false)
    expect(chunksSent(bing).sort()).toEqual([0, 1])
  })
})

describe('转发', () => {
  it('合并转发后对方能打开：原发送者、顺序不变，里面的文件能下载；同一个请求 ID 重试不重复发', async () => {
    const data = randomBytes(CHUNK + 99)
    const info = await finished(uploads(jia).add(source(data, '转发的文件.bin'), { purpose: 'chat', conv_id: conv }))
    const ids = [await jia.sendText(conv, '第一条')]
    await yi.received(conv, ids[0]!)
    ids.push(await yi.sendText(conv, '第二条'))
    await jia.received(conv, ids[1]!)
    ids.push(await jia.engine.sendMessage(conv, 'file', { file: { id: info.id } }))
    await jia.received(conv, ids[2]!)

    // 丙不在原来的群里，转到另一个有丙的群（不用单聊：messages.test.ts 要数甲丙单聊的未读）；请求里的先后不影响顺序
    const target = (await jia.client.convs.createGroup({ name: '合并转发目标群', user_ids: [ACCOUNTS.bing.id] })).id
    const req = { id: uuid7(), msg_ids: [...ids].reverse(), mode: 'merged', target_conv_ids: [target] }
    const { items } = await jia.client.convs.forward(conv, req)
    const recordId = items[0]!.msg_ids![0]!
    const message = await bing.received(target, recordId)
    expect(message).toMatchObject({ kind: 'chat_record', sender_id: ACCOUNTS.jia.id })
    expect(recordView(message.kind, message.content)).toMatchObject({ title: '文件测试群的聊天记录', total: 3 })
    const entries = recordEntries(message.content)
    expect(entries.map((e) => e.senderName)).toEqual([ACCOUNTS.jia.name, ACCOUNTS.yi.name, ACCOUNTS.jia.name])
    expect(entries.slice(0, 2).map((e) => e.segments[0]?.text)).toEqual(['第一条', '第二条'])
    expect(entries[2]!.file).toMatchObject({ name: '转发的文件.bin', size: data.length })
    expect(sha256((await download(bing, entries[2]!.file!.id)).body)).toBe(sha256(data))

    expect((await jia.client.convs.forward(conv, req)).items).toEqual(items)
    expect((await bing.messages(target)).filter((m) => m.id === recordId)).toHaveLength(1)
  })

  it('逐条转发：顺序和原来一致，发送者是转发人；目标各自成功或失败；选了撤回的整个不发', async () => {
    const ids: string[] = []
    for (const text of ['甲', '乙', '丙']) ids.push(await yi.sendText(conv, text))
    for (const id of ids) await jia.received(conv, id)
    const target = (await jia.client.convs.createGroup({ name: '转发目标群', user_ids: [ACCOUNTS.bing.id] })).id
    const muted = (await yi.client.convs.createGroup({ name: '禁言的群', user_ids: [ACCOUNTS.jia.id] })).id
    await yi.client.convs.update(muted, { mute_all: true })

    const { items } = await jia.client.convs.forward(conv, { id: uuid7(), msg_ids: [ids[2]!, ids[0]!, ids[1]!], mode: 'each', target_conv_ids: [muted, target] })
    expect(items[0]).toMatchObject({ conv_id: muted, err: { code: 'conv_muted' } })
    const sent = items[1]!.msg_ids!
    await bing.received(target, sent[2]!)
    const list = (await bing.messages(target)).filter((m) => sent.includes(m.id))
    expect(list.map((m) => (m.content as { text: string }).text)).toEqual(['甲', '乙', '丙'])
    expect(list.map((m) => m.sender_id)).toEqual(Array(3).fill(ACCOUNTS.jia.id))

    await yi.engine.recallMessage(conv, ids[1]!)
    expect(await failure(jia.client.convs.forward(conv, { id: uuid7(), msg_ids: ids, mode: 'each', target_conv_ids: [target] }))).toMatchObject({
      status: 400, code: 'invalid_request', details: { msg_ids: [ids[1]] },
    })
  })
})

describe('缩略图', () => {
  /** 等 worker 处理完：取到缩略图，或得到最终的错误。 */
  const thumbnail = (t: Terminal, fileId: number): Promise<Blob | { code?: string }> =>
    until('缩略图有结果', async () => {
      const r = await t.client.files.thumbnail(fileId).catch((e: { code?: string }) => e)
      return 'code' in r && r.code === 'preview_not_ready' ? undefined : r
    }, 20_000)

  it('worker 生成最长边 400 像素的 JPEG，对方能取到', async () => {
    const info = await finished(uploads(jia).add(source(png(1200, 600), '照片.png'), { purpose: 'chat', conv_id: conv }))
    expect(info).toMatchObject({ mime: 'image/png', preview: { kind: 'image', status: 'ready' } })
    expect(['pending', 'ready']).toContain(info.thumb_status)
    const msgId = await jia.engine.sendMessage(conv, 'image', { file: { id: info.id }, width: 1200, height: 600 })
    const message = await yi.received(conv, msgId)
    expect(message.content).toMatchObject({ width: 1200, height: 600, file: { name: '照片.png' } })
    const { file } = message.content as FileContent

    const blob = await thumbnail(yi, file.id)
    if (!(blob instanceof Blob)) throw new Error(`取缩略图失败：${blob.code}`)
    expect(blob.type).toBe('image/jpeg')
    expect(jpegSize(Buffer.from(await blob.arrayBuffer()))).toEqual({ width: 400, height: 200 })
    expect((await yi.client.files.info(file.id)).thumb_status).toBe('ready')
  })

  it('图片打不开：缩略图记为失败，文件照样能下载', async () => {
    const data = randomBytes(5000)
    const info = await finished(uploads(jia).add(source(data, '坏图.png'), { purpose: 'chat', conv_id: conv }))
    expect(await thumbnail(jia, info.id)).toMatchObject({ status: 409, code: 'preview_unavailable', details: { reason: 'convert_failed' } })
    expect((await jia.client.files.info(info.id)).thumb_status).toBe('failed')
    expect(sha256((await download(jia, info.id)).body)).toBe(sha256(data))
  })
})
