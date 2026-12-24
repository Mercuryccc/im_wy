import type { FilePolicyResponse } from '@im/protocol'
import { describe, expect, it, vi } from 'vitest'
import { hashInThread, sha256Of, type FileHasher } from './file-hash'
import { ApiError } from './rest'
import { Sha256, sha256Hex } from './sha256'
import { FakeFileServer, memorySource, testBytes } from './test-file-server'
import { decodeBitmap, encodeBitmap, fileExtension, isTransient, UploadManager, uploadErrorText, uploadProblem, type UploadJournal, type UploadManagerOptions, type UploadRecord, type UploadSnapshot } from './upload'

const enc = new TextEncoder()

/** 等到快照满足条件（单测里 sleep 是立即返回的，几轮微任务就能走完）。 */
async function until(mgr: UploadManager, id: string, ok: (s: UploadSnapshot) => boolean, rounds = 2000): Promise<UploadSnapshot> {
  for (let i = 0; i < rounds; i++) {
    const s = mgr.get(id)!.snapshot
    if (ok(s)) return s
    await new Promise((r) => setTimeout(r, 0))
  }
  throw new Error(`等不到期望状态，当前：${JSON.stringify(mgr.get(id)!.snapshot)}`)
}

function setup(opts: { now?: () => number; hasher?: FileHasher; maxActive?: number; journal?: UploadJournal; policyStore?: UploadManagerOptions['policyStore'] } = {}) {
  const server = new FakeFileServer()
  const mgr = new UploadManager({
    api: server.api,
    hasher: opts.hasher ?? hashInThread,
    maxActive: opts.maxActive,
    journal: opts.journal,
    policyStore: opts.policyStore,
    now: opts.now,
    sleep: (_ms, signal) => (signal?.aborted ? Promise.reject(new DOMException('已取消', 'AbortError')) : Promise.resolve()),
  })
  return { server, mgr }
}

/** 慢网络：crowded 说这一块会不会受影响；受影响的块和别的块同时传时平分带宽，5 分钟收不完，被服务端断开。 */
function slowNet(crowded: (index: number) => boolean) {
  let t = 0
  const { server, mgr } = setup({ now: () => t })
  const net = { most: 0, cut: 0, slow: true }
  const put = server.api.putChunk.bind(server.api)
  let busy = 0
  server.api.putChunk = async (...args) => {
    net.most = Math.max(net.most, (busy += 1))
    await new Promise((r) => setTimeout(r, 1))
    const lost = crowded(args[1]) && busy > 1
    if (lost) await new Promise((r) => setTimeout(r, 1))
    busy -= 1
    if (!lost) return put(...args)
    net.cut += 1
    t += 300_000
    throw new TypeError('Failed to fetch')
  }
  return { server, mgr, net }
}

describe('SHA-256', () => {
  it('与标准向量一致', () => {
    expect(sha256Hex(new Uint8Array())).toBe('e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855')
    expect(sha256Hex(enc.encode('abc'))).toBe('ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad')
    expect(sha256Hex(enc.encode('abcdbcdecdefdefgefghfghighijhijkijkljklmklmnlmnomnopnopq'))).toBe(
      '248d6a61d20638b8e5c026930c3e6039a33ce45964ff2167f6ecedd419db06c1',
    )
  })

  it('任意切分流式输入，结果与一次输入相同', () => {
    const data = testBytes(10_000)
    const whole = sha256Hex(data)
    for (const step of [1, 7, 63, 64, 65, 1000, 4096]) {
      const h = new Sha256()
      for (let p = 0; p < data.length; p += step) h.update(data.subarray(p, p + step))
      expect(h.hex()).toBe(whole)
    }
  })

  it('crypto.subtle 与纯 TS 实现一致，多段拼接也一样', async () => {
    const a = testBytes(3000, 7)
    const b = testBytes(500, 9)
    expect(await sha256Of(a)).toBe(sha256Hex(a))
    expect(await sha256Of(a, b)).toBe(sha256Hex(a, b))
  })

  it('主线程分段计算整文件，按段报告进度', async () => {
    const data = testBytes(9 * 1024 * 1024 + 5)
    const progress: number[] = []
    const sha = await hashInThread(memorySource(data), { onProgress: (done) => progress.push(done) })
    expect(sha).toBe(sha256Hex(data))
    expect(progress).toEqual([4 * 1024 * 1024, 8 * 1024 * 1024, data.length])
  })
})

describe('预检与位图', () => {
  const policy = { max_file_size: 4294967296, type_rule: 'blacklist', extensions: ['exe', 'bat'], chunk_size: 8388608, upload_parallel: 3 }

  it('扩展名取最后一个点之后、转小写', () => {
    expect(fileExtension('报告.Final.DOCX')).toBe('docx')
    expect(fileExtension('README')).toBe('')
    expect(fileExtension('.bashrc')).toBe('')
    expect(fileExtension('a.')).toBe('')
  })

  it('文件名、空文件、大小上限和黑白名单', () => {
    expect(uploadProblem('a.txt', 10, policy)).toBeUndefined()
    expect(uploadProblem('', 10, policy)).toBe('文件名不能为空')
    expect(uploadProblem('x'.repeat(256), 10, policy)).toContain('文件名太长')
    expect(uploadProblem('a:b.txt', 10, policy)).toContain('不能含有')
    expect(uploadProblem('a\tb.txt', 10, policy)).toContain('不能含有')
    expect(uploadProblem('a.txt', 0, policy)).toBe('不能发送空文件')
    expect(uploadProblem('a.iso', 4294967297, policy)).toBe('文件超过 4 GB 的上限')
    expect(uploadProblem('setup.EXE', 10, policy)).toBe('管理员不允许发送 .exe 文件')
    expect(uploadProblem('Makefile', 10, policy)).toBeUndefined()
    const white = { ...policy, type_rule: 'whitelist', extensions: ['pdf'] }
    expect(uploadProblem('a.pdf', 10, white)).toBeUndefined()
    expect(uploadProblem('a.doc', 10, white)).toBe('管理员不允许发送 .doc 文件')
    expect(uploadProblem('Makefile', 10, white)).toContain('没有扩展名')
    // 取不到策略时只查文件名和空文件
    expect(uploadProblem('a.exe', 10, undefined)).toBeUndefined()
  })

  it('位图按高位在前（files.md 的例子：第 0、1、2、5 块 → "5AA="）', () => {
    const bits = Array.from({ length: 10 }, (_, i) => [0, 1, 2, 5].includes(i))
    expect(encodeBitmap(bits)).toBe('5AA=')
    expect(decodeBitmap('5AA=', 10)).toEqual(bits)
    expect(decodeBitmap('', 3)).toEqual([false, false, false])
    expect(decodeBitmap('不是base64', 2)).toEqual([false, false])
  })

  it('网络错误、5xx 可以重试，4xx 和读文件失败不行', () => {
    expect(isTransient(new TypeError('Failed to fetch'))).toBe(true)
    expect(isTransient(new ApiError(502, 'internal', '网关错误'))).toBe(true)
    expect(isTransient(new ApiError(404, 'not_found', '不存在'))).toBe(false)
    expect(isTransient(new DOMException('读不到', 'NotReadableError'))).toBe(false)
  })

  it('读文件失败显示中文原因，不把浏览器的英文报错给用户看', () => {
    const err = new DOMException('The requested file could not be read, typically due to permission problems.', 'NotReadableError')
    expect(uploadErrorText(err)).toBe('读取文件失败，文件可能已被移动、删除或修改')
  })
})

describe('UploadManager', () => {
  it('分块上传：3 路并发，完成后拿到文件信息', async () => {
    const { server, mgr } = setup()
    const data = testBytes(10 * 1024 + 300)
    const task = mgr.add(memorySource(data), { purpose: 'chat', conv_id: 2048 }, { kind: 'file' })
    const s = await until(mgr, task.id, (x) => x.phase === 'done')
    expect(s.file?.size).toBe(data.length)
    expect(s.instant).toBe(false)
    expect(s.sent).toBe(data.length)
    expect(s.meta).toEqual({ kind: 'file' })
    expect(server.blobs.get(sha256Hex(data))).toEqual(data)
    expect(server.chunkCalls()).toBe(11)
    expect(server.calls.filter((c) => c === 'complete')).toHaveLength(1)
  })

  it('服务器已有相同内容：回答挑战后秒传完成，不传分块', async () => {
    const { server, mgr } = setup()
    const data = testBytes(5000, 3)
    server.blobs.set(sha256Hex(data), data)
    const task = mgr.add(memorySource(data, 'V1 技术设计.docx'), { purpose: 'chat', conv_id: 2048 })
    const s = await until(mgr, task.id, (x) => x.phase === 'done')
    expect(s.instant).toBe(true)
    expect(server.calls).toContain('proof')
    expect(server.chunkCalls()).toBe(0)
  })

  it('秒传答错：按普通分块上传', async () => {
    const { server, mgr } = setup()
    const data = testBytes(3000, 4)
    server.blobs.set(sha256Hex(data), data)
    server.rejectProof = true
    const task = mgr.add(memorySource(data), { purpose: 'chat', conv_id: 2048 })
    const s = await until(mgr, task.id, (x) => x.phase === 'done')
    expect(s.instant).toBe(false)
    expect(server.chunkCalls()).toBe(3)
  })

  it('断网：分块按 1、2、4 秒退避重试后停在“网络中断”，恢复后只传缺的块', async () => {
    const { server, mgr } = setup()
    const data = testBytes(10 * 1024, 5)
    let offline = false
    server.chunkFault = (index) => (offline || index >= 4 ? ((offline = true), new TypeError('Failed to fetch')) : undefined)
    const sleeps: number[] = []
    const slept = mgr.sleep
    ;(mgr as unknown as { sleep: typeof slept }).sleep = (ms, signal) => {
      sleeps.push(ms)
      return slept(ms, signal)
    }
    const task = mgr.add(memorySource(data), { purpose: 'chat', conv_id: 2048 })
    const s = await until(mgr, task.id, (x) => x.phase === 'interrupted')
    expect(s.error).toMatch(/^网络中断，已暂停在 \d+%$/)
    expect([...new Set(sleeps)].sort((a, b) => a - b)).toEqual([1000, 2000, 4000])

    offline = false
    server.chunkFault = undefined
    mgr.networkRestored()
    const done = await until(mgr, task.id, (x) => x.phase === 'done')
    expect(done.resumedFrom).toBeGreaterThan(0)
    expect(server.blobs.get(sha256Hex(data))).toEqual(data)
    // 中断前已经收到的块没有重传（前 3 块一定在断网前传完）
    for (const i of [0, 1, 2]) expect(server.attemptsOf(i)).toBe(1)
  })

  it('网络太慢，几块同时传都到不了时限就被服务端断开：改成一次一块，已收到的不重传，能传完', async () => {
    const { server, mgr, net } = slowNet((i) => i >= 3) // 前三块网络还好
    const data = testBytes(9 * 1024, 6)
    const task = mgr.add(memorySource(data), { purpose: 'chat', conv_id: 2048 })
    await until(mgr, task.id, (x) => x.phase === 'done')
    expect(server.blobs.get(sha256Hex(data))).toEqual(data)
    expect([net.most, server.chunkCalls()]).toEqual([3, 9])
    expect(net.cut).toBeLessThanOrEqual(3)
  })

  it('网络太慢时几个文件一起传：合计一次一块，都能传完，等着时能暂停；传完后新加的恢复并发', async () => {
    const { server, mgr, net } = slowNet(() => net.slow)
    const files = [6, 7, 8].map((seed) => testBytes(8 * 1024, seed))
    const [a, b, c] = files.map((f) => mgr.add(memorySource(f), { purpose: 'chat', conv_id: 2048 }))
    await until(mgr, a!.id, () => net.cut >= 6) // 两个文件各三块，都被断开
    net.most = 0
    await until(mgr, b!.id, (x) => x.sent > 0)
    b!.pause()
    await until(mgr, a!.id, (x) => x.phase === 'done')
    b!.resume()
    for (const t of [b, c]) await until(mgr, t!.id, (x) => x.phase === 'done')
    for (const f of files) expect(server.blobs.get(sha256Hex(f))).toEqual(f)
    expect([net.most, net.cut]).toEqual([1, 6])

    net.slow = false
    const d = mgr.add(memorySource(testBytes(8 * 1024, 9)), { purpose: 'chat', conv_id: 2048 })
    await until(mgr, d.id, (x) => x.phase === 'done')
    expect(net.most).toBe(3)
  })

  it('同一个文件往同一会话发两次，取消一个：另一个接着传，不从头来；都取消了才删服务端的会话', async () => {
    const data = testBytes(20 * 1024, 6)
    const target = { purpose: 'chat', conv_id: 2048 } as const
    for (const early of [false, true]) {
      const { server, mgr } = setup()
      // 第 6 块起等第二个取消了再收
      const put = server.api.putChunk.bind(server.api)
      let go!: () => void
      const canceled = new Promise<void>((r) => (go = r))
      server.api.putChunk = async (...args) => {
        if (args[1] >= 5) await canceled
        return put(...args)
      }
      const first = mgr.add(memorySource(data), target)
      await until(mgr, first.id, (x) => x.sent >= 5 * 1024)
      const create = server.api.createUpload.bind(server.api)
      let answer!: () => void
      const asked = new Promise<void>((onAsked) => {
        server.api.createUpload = async (req) => {
          onAsked()
          if (early) await new Promise<void>((r) => (answer = r))
          return create(req)
        }
      })
      const second = mgr.add(memorySource(data), target)
      // 创建请求还在路上就取消，或者传到一半再取消
      if (early) await asked
      else await until(mgr, second.id, (x) => x.sent > 0)
      second.cancel()
      if (early) answer()
      await until(mgr, second.id, (x) => x.phase === 'canceled')
      await new Promise((r) => setTimeout(r, 5))
      go()
      await until(mgr, first.id, (x) => x.phase === 'done')
      expect([server.calls.filter((c) => c === 'create').length, server.calls.includes('cancel')]).toEqual([2, false])
    }
    const { server, mgr } = setup()
    // 第 6 块起一直不返回：不然取消之前可能已经传完
    const put = server.api.putChunk.bind(server.api)
    server.api.putChunk = (...args) => (args[1] >= 5 ? new Promise(() => undefined) : put(...args))
    const both = [mgr.add(memorySource(data), target), mgr.add(memorySource(data), target)]
    for (const t of both) await until(mgr, t.id, (x) => x.sent > 0)
    for (const t of both) t.cancel()
    expect(server.calls.filter((c) => c === 'cancel')).toHaveLength(1)
  })

  it('暂停后不再发新块；继续时从断点接着传', async () => {
    const { server, mgr } = setup()
    const data = testBytes(20 * 1024, 6)
    // 分块请求是异步发出的，回调执行时 task 已经赋值
    server.chunkFault = (index) => {
      if (index === 5) task.pause()
      return undefined
    }
    const task = mgr.add(memorySource(data), { purpose: 'chat', conv_id: 2048 })
    await until(mgr, task.id, (x) => x.phase === 'paused')
    await new Promise((r) => setTimeout(r, 20))
    const sentWhilePaused = server.chunkCalls()
    await new Promise((r) => setTimeout(r, 20))
    expect(server.chunkCalls()).toBe(sentWhilePaused)
    server.chunkFault = undefined
    task.resume()
    const s = await until(mgr, task.id, (x) => x.phase === 'done')
    expect(s.resumedFrom).toBeGreaterThan(0)
    expect(server.calls).toContain('get')
    expect(server.blobs.get(sha256Hex(data))).toEqual(data)
  })

  it('取消：删除服务端的上传会话', async () => {
    const { server, mgr } = setup()
    const data = testBytes(20 * 1024, 8)
    server.chunkFault = (index) => {
      if (index === 3) task.cancel()
      return undefined
    }
    const task = mgr.add(memorySource(data), { purpose: 'chat', conv_id: 2048 })
    await until(mgr, task.id, (x) => x.phase === 'canceled')
    await new Promise((r) => setTimeout(r, 10))
    expect(server.calls).toContain('cancel')
    expect(server.sessions.size).toBe(0)
  })

  it('创建、秒传应答的响应在路上时取消、暂停：不再往下传，不会变成传完，也不留上传会话和记录', async () => {
    const run = async (name: 'createUpload' | 'proof', stop: 'cancel' | 'pause') => {
      const records = new Map<string, UploadRecord>()
      const { server, mgr } = setup({ journal: { save: (r) => void records.set(r.taskId, r), remove: (id) => void records.delete(id) } })
      const data = testBytes(5 * 1024, 40)
      if (name === 'proof') server.blobs.set(sha256Hex(data), data)
      let go = (): void => undefined
      const wait = new Promise<void>((r) => (go = r))
      const api = server.api as unknown as Record<string, (...a: unknown[]) => Promise<unknown>>
      const real = api[name]!
      let asked = false
      api[name] = async (...a) => {
        const res = await real(...a)
        asked = true
        await wait
        return res
      }
      const task = mgr.add(memorySource(data), { purpose: 'chat', conv_id: 2048 })
      const phases: string[] = []
      mgr.onChange((s) => phases.push(s.phase))
      await vi.waitFor(() => expect(asked).toBe(true))
      task[stop]()
      phases.length = 0
      go()
      await new Promise((r) => setTimeout(r, 20))
      return { server, mgr, task, phases, records }
    }
    for (const name of ['createUpload', 'proof'] as const) {
      const { server, task, phases, records } = await run(name, 'cancel')
      expect([task.phase, phases, server.chunkCalls(), server.sessions.size, records.size], name).toEqual(['canceled', [], 0, 0, 0])
    }
    for (const name of ['createUpload', 'proof'] as const) {
      const { server, mgr, task, phases } = await run(name, 'pause')
      expect([task.phase, phases, server.chunkCalls()], name).toEqual(['paused', [], 0])
      task.resume()
      await until(mgr, task.id, (x) => x.phase === 'done')
    }
    // 暂停以后再取消：会话也删掉
    const { server, task } = await run('createUpload', 'pause')
    task.cancel()
    await new Promise((r) => setTimeout(r, 10))
    expect(server.sessions.size).toBe(0)
  })

  it('分块校验不一致重传这一块；频率限制等一会儿再试', async () => {
    const { server, mgr } = setup()
    const data = testBytes(4 * 1024, 10)
    server.chunkFault = (index, attempt) => {
      if (index === 1 && attempt === 1) return new ApiError(400, 'chunk_hash_mismatch', '分块校验不一致')
      if (index === 2 && attempt <= 3) return new ApiError(429, 'rate_limited', '太频繁')
      return undefined
    }
    const task = mgr.add(memorySource(data), { purpose: 'chat', conv_id: 2048 })
    await until(mgr, task.id, (x) => x.phase === 'done')
    expect(server.attemptsOf(1)).toBe(2)
    expect(server.attemptsOf(2)).toBe(4)
  })

  it('上传会话过期：用相同参数重新创建再传', async () => {
    const { server, mgr } = setup()
    const data = testBytes(6 * 1024, 11)
    let expired = false
    server.chunkFault = (index) => {
      if (index === 2 && !expired) {
        expired = true
        server.sessions.clear()
        return new ApiError(410, 'upload_expired', '上传会话已过期')
      }
      return undefined
    }
    const task = mgr.add(memorySource(data), { purpose: 'chat', conv_id: 2048 })
    await until(mgr, task.id, (x) => x.phase === 'done')
    expect(server.calls.filter((c) => c === 'create')).toHaveLength(2)
    expect(server.blobs.get(sha256Hex(data))).toEqual(data)
  })

  it('完成时整文件校验不一致：重新计算校验值再传一次', async () => {
    let hashes = 0
    const hasher: FileHasher = (src, o) => {
      hashes++
      return hashInThread(src, o)
    }
    const { server, mgr } = setup({ hasher })
    const data = testBytes(3 * 1024, 12)
    let failed = false
    server.completeFault = () => {
      if (failed) return undefined
      failed = true
      server.sessions.clear()
      return new ApiError(422, 'file_hash_mismatch', '整文件校验不一致')
    }
    const task = mgr.add(memorySource(data), { purpose: 'chat', conv_id: 2048 })
    await until(mgr, task.id, (x) => x.phase === 'done')
    expect(hashes).toBe(2)
  })

  it('服务端拒绝（类型被禁止）：失败并给出原因，可以重试', async () => {
    const { server, mgr } = setup()
    const create = server.api.createUpload
    server.api.createUpload = vi.fn(async () => {
      throw new ApiError(400, 'file_type_not_allowed', '类型被禁止', { ext: 'exe', type_rule: 'blacklist' })
    })
    const task = mgr.add(memorySource(testBytes(100), 'setup.exe'), { purpose: 'chat', conv_id: 2048 })
    const s = await until(mgr, task.id, (x) => x.phase === 'failed')
    expect(s.error).toBe('管理员不允许发送 .exe 文件')
    expect(s.errorCode).toBe('file_type_not_allowed')
    server.api.createUpload = create
    task.resume()
    await until(mgr, task.id, (x) => x.phase === 'done')
  })

  it('同时最多进行 2 个，其余排队；同一个文件再发不重新算校验值', async () => {
    let hashes = 0
    const hasher: FileHasher = (src, o) => {
      hashes++
      return hashInThread(src, o)
    }
    const { mgr } = setup({ hasher })
    const files = [1, 2, 3].map((n) => memorySource(testBytes(4 * 1024, n + 20), `f${n}.bin`))
    const tasks = files.map((f) => mgr.add(f, { purpose: 'chat', conv_id: 2048 }))
    expect(tasks.map((t) => t.phase)).toEqual(['hashing', 'hashing', 'queued'])
    for (const t of tasks) await until(mgr, t.id, (x) => x.phase === 'done')
    expect(hashes).toBe(3)
    const again = mgr.add(files[0]!, { purpose: 'chat', conv_id: 1024 })
    await until(mgr, again.id, (x) => x.phase === 'done')
    expect(hashes).toBe(3)
  })

  it('服务器连不上时用存下的文件策略，过了 5 分钟也不去请求', async () => {
    let [now, down, asked] = [0, false, 0]
    const policy = { max_file_size: 100, type_rule: 'blacklist', extensions: ['exe'], chunk_size: 10, upload_parallel: 1 }
    const api = { policy: async () => ((asked += 1), policy) } as unknown as FakeFileServer['api']
    const mgr = new UploadManager({ api, hasher: hashInThread, now: () => now, offline: () => down })
    down = true
    // 从来没有取到过：只按默认的 4 GB 上限检查
    expect(await mgr.check({ name: 'a.exe', size: 1 })).toBeUndefined()
    expect(await mgr.check({ name: 'a.iso', size: 4 * 1024 ** 3 + 1 })).toBe('文件超过 4 GB 的上限')
    down = false
    expect(await mgr.check({ name: 'a.exe', size: 1 })).toContain('.exe')
    now = 3600_000
    down = true
    expect(await mgr.check({ name: 'a.exe', size: 1 })).toContain('.exe')
    expect(asked).toBe(1)
  })

  it('重新打开客户端时服务器连不上：用上次存在本机的策略', async () => {
    let saved: FilePolicyResponse | undefined
    const policyStore = { load: async () => saved, save: async (p: FilePolicyResponse) => void (saved = p) }
    const { server, mgr } = setup({ policyStore })
    server.policyValue = { ...server.policyValue, extensions: ['exe'], max_file_size: 100 }
    await mgr.policy()
    const again = new UploadManager({ api: server.api, hasher: hashInThread, offline: () => true, policyStore })
    expect(await again.check({ name: 'a.exe', size: 1 })).toBe('管理员不允许发送 .exe 文件')
    expect(await again.check({ name: 'a.txt', size: 101 })).toContain('的上限')
  })

  it('预检用文件策略（缓存），不合规直接给出原因', async () => {
    const { server, mgr } = setup()
    server.policyValue = { ...server.policyValue, extensions: ['exe'] }
    expect(await mgr.check({ name: 'a.exe', size: 1 })).toBe('管理员不允许发送 .exe 文件')
    expect(await mgr.check({ name: 'a.txt', size: 1 })).toBeUndefined()
    expect(server.calls.filter((c) => c === 'policy')).toHaveLength(1)
  })

  it('桌面端按记录恢复：已知校验值和上传会话，不重新计算、只传缺的块', async () => {
    let hashes = 0
    const hasher: FileHasher = (src, o) => {
      hashes++
      return hashInThread(src, o)
    }
    const { server, mgr } = setup({ hasher })
    const data = testBytes(5 * 1024, 30)
    const sha = sha256Hex(data)
    const session = await server.api.createUpload({ name: 'a.bin', size: data.length, sha256: sha, purpose: 'chat', conv_id: 2048 })
    await server.api.putChunk(session.upload_id, 0, data.slice(0, 1024).buffer, sha256Hex(data.slice(0, 1024)))
    const task = mgr.restore(
      { taskId: 'up-restored', name: 'a.bin', size: data.length, sha256: sha, target: { purpose: 'chat', conv_id: 2048 }, uploadId: session.upload_id, createdAt: 1 },
      memorySource(data, 'a.bin'),
    )
    const s = await until(mgr, task.id, (x) => x.phase === 'done')
    expect(hashes).toBe(0)
    expect(s.resumedFrom).toBe(1024)
    expect(server.attemptsOf(0)).toBe(1)
  })

  it('桌面端写记录：带本机路径、校验值和上传会话，传完删掉', async () => {
    const saved: UploadRecord[] = []
    const removed: string[] = []
    const { mgr } = setup({ journal: { save: (r) => void saved.push(r), remove: (id) => void removed.push(id) } })
    const data = testBytes(3 * 1024, 31)
    const task = mgr.add({ ...memorySource(data, '巡检.bin'), path: 'D:\\资料\\巡检.bin' }, { purpose: 'chat', conv_id: 2048 }, { kind: 'file' })
    await until(mgr, task.id, (x) => x.phase === 'done')
    const last = saved.at(-1)!
    expect(last).toMatchObject({ taskId: task.id, name: '巡检.bin', path: 'D:\\资料\\巡检.bin', size: data.length, sha256: sha256Hex(data), meta: { kind: 'file' } })
    expect(last.uploadId).toBeTruthy()
    expect(removed).toEqual([task.id])
  })
})
