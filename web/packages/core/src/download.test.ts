import type { FileInfo } from '@im/protocol'
import { describe, expect, it, vi } from 'vitest'
import { DownloadManager, interruptReason, type DownloadManagerOptions, type DownloadSink, type DownloadSnapshot } from './download'
import { ApiError, IncompleteError } from './rest'

const PATH = 'D:\\资料\\方案.zip'
const FILE = { id: 7, name: '方案.zip', size: 10 }

/** 假服务器：一个文件，可以中途换内容、断开、报错。 */
class Server {
  content = '0123456789'
  parts: string[] = []
  infos = 0
  /** 每次取一段之前调用；抛出就是这次失败。 */
  before: (begin: number) => void | Promise<void> = () => undefined

  sha(): string {
    return `sha(${this.content})`
  }

  api: DownloadManagerOptions['api'] = {
    info: async (id) => {
      this.infos++
      return { id, name: FILE.name, size: this.content.length, sha256: this.sha() } as FileInfo
    },
    downloadPart: async (_id, begin, end, sha256) => {
      this.parts.push(`${begin}-${end}`)
      await this.before(begin)
      if (sha256 !== this.sha()) return undefined
      return new TextEncoder().encode(this.content.slice(begin, end)).buffer as ArrayBuffer
    },
  }
}

/** 假磁盘：临时文件按“路径|校验值”存，改名后进 saved；target 就是那里的内容。 */
class Disk implements DownloadSink {
  parts = new Map<string, string>()
  saved = new Map<string, string>()
  writeError?: unknown
  /** 写进去的内容坏掉（核对时发现）。 */
  corrupt = false
  target = async (path: string): Promise<string | null> => this.saved.get(path) ?? null
  open = async (path: string, sha: string): Promise<number> => {
    const key = `${path}|${sha}`
    if (!this.parts.has(key)) this.parts.set(key, '')
    return this.parts.get(key)!.length
  }
  write = async (path: string, sha: string, offset: number, data: ArrayBuffer): Promise<void> => {
    if (this.writeError) throw this.writeError
    const key = `${path}|${sha}`
    if (!this.parts.has(key)) throw new Error('临时文件不在了')
    this.parts.set(key, this.parts.get(key)!.slice(0, offset) + (this.corrupt ? '#'.repeat(data.byteLength) : new TextDecoder().decode(data)))
  }
  finish = async (path: string, sha: string, size: number, replace: string | null): Promise<string | null> => {
    const key = `${path}|${sha}`
    const text = this.parts.get(key)
    if (text === undefined) throw new Error('临时文件不在了')
    this.parts.delete(key)
    if (`sha(${text})` !== sha || text.length !== size) return null
    const to = (await this.target(path)) === replace || !this.saved.has(path) ? path : `${path} (2)`
    this.saved.set(to, text)
    return to
  }
  discard = async (path: string, sha: string): Promise<void> => void this.parts.delete(`${path}|${sha}`)
}

function setup(options: Partial<DownloadManagerOptions> = {}) {
  const server = new Server()
  const disk = new Disk()
  const waits: number[] = []
  let clock = 0
  const m = new DownloadManager({
    api: server.api, sink: disk, segment: 4, now: () => (clock += 100), sleep: async (ms) => void waits.push(ms), ...options,
  })
  const seen: DownloadSnapshot[] = []
  m.onChange((s) => seen.push(s))
  const last = (id?: string) => seen.filter((s) => !id || s.id === id).at(-1)
  const until = (phase: string, id?: string) => vi.waitFor(() => expect(last(id)?.phase).toBe(phase))
  return { server, disk, waits, m, seen, last, until }
}

const offline = () => {
  throw new TypeError('Failed to fetch')
}

describe('下载', () => {
  it('分段取回，核对后才放到选好的位置', async () => {
    const { server, disk, m, seen, last, until } = setup()
    m.add(FILE, PATH)
    await until('done')
    expect(server.parts).toEqual(['0-4', '4-8', '8-10'])
    expect(disk.saved.get(PATH)).toBe('0123456789')
    expect(disk.parts.size).toBe(0)
    expect(last()).toMatchObject({ received: 10, size: 10, speed: 0, finishedAt: expect.any(Number) })
    expect(seen.map((s) => s.received).filter((v, i, a) => v !== a[i - 1])).toEqual([0, 4, 8, 10])
    expect(seen.find((s) => s.received === 4)!.speed).toBeGreaterThan(0)
    expect(m.holder(PATH)).toBeUndefined()
  })

  it('断开后停在已下好的地方，网络恢复后从那里接着下，不重来', async () => {
    const { server, disk, waits, m, last, until } = setup()
    server.before = (begin) => (begin >= 4 ? offline() : undefined)
    m.add(FILE, PATH)
    await until('interrupted')
    expect(waits).toEqual([1000, 2000, 4000])
    expect(last()).toMatchObject({ received: 4, speed: 0 })
    expect(disk.saved.size).toBe(0)
    server.before = () => undefined
    server.parts = []
    m.networkRestored()
    await until('done')
    expect(server.parts).toEqual(['4-8', '8-10'])
    expect(disk.saved.get(PATH)).toBe('0123456789')
  })

  it('磁盘上已有下了一半的（上次退出时留下的），接着下', async () => {
    const { server, disk, m, until } = setup()
    disk.parts.set(`${PATH}|${server.sha()}`, '01234')
    m.add(FILE, PATH)
    await until('done')
    expect(server.parts).toEqual(['5-9', '9-10'])
    expect(disk.saved.get(PATH)).toBe('0123456789')
  })

  it('短暂断开自己重试，服务端 5xx 也一样', async () => {
    const { server, waits, m, until } = setup()
    const faults: unknown[] = [new TypeError('x'), new ApiError(503, 'internal', '')]
    server.before = () => {
      const e = faults.shift()
      if (e) throw e
    }
    m.add(FILE, PATH)
    await until('done')
    expect(waits).toEqual([1000, 2000])
    expect(server.parts).toEqual(['0-4', '0-4', '0-4', '4-8', '8-10'])
  })

  it('断开期间文件变了：丢掉旧的，按新内容从头下', async () => {
    const { server, disk, m, last, until } = setup()
    server.before = (begin) => {
      if (begin === 4) server.content = 'abcdefghijkl'
    }
    m.add(FILE, PATH)
    await until('done')
    expect(server.parts).toEqual(['0-4', '4-8', '0-4', '4-8', '8-12'])
    expect(disk.saved.get(PATH)).toBe('abcdefghijkl')
    expect(disk.parts.size).toBe(0)
    expect(last()!.size).toBe(12)
  })

  it('核对不上就从头再下；一直不对时报失败，不留文件', async () => {
    const { server, disk, m, last, until } = setup()
    disk.corrupt = true
    const { id } = m.add(FILE, PATH)
    await until('failed')
    expect(server.parts.filter((p) => p === '0-4')).toHaveLength(3)
    expect((last()!.error as Error).message).toBe('下载的内容和服务器上的不一致，请重试')
    expect(disk.saved.size + disk.parts.size).toBe(0)
    disk.corrupt = false
    m.resume(id)
    await until('done')
    expect(last()!.error).toBeUndefined()
  })

  it('写不进磁盘时停下并给出原因，腾出空间后重试从断点接着下', async () => {
    const { server, disk, m, last, until } = setup()
    const full = new Error('磁盘空间不够，清出空间后再重试')
    server.before = (begin) => {
      if (begin === 4) disk.writeError = full
    }
    const { id } = m.add(FILE, PATH)
    await until('failed')
    expect(last()!.error).toBe(full)
    expect(m.holder(PATH)).toBeUndefined()
    server.before = () => undefined
    disk.writeError = undefined
    server.parts = []
    m.resume(id)
    await until('done')
    expect(server.parts[0]).toBe('4-8')
  })

  it('文件撤回或过期后不能再下，删掉临时文件', async () => {
    const { server, disk, m, last, until } = setup()
    server.before = (begin) => {
      if (begin === 4) throw new ApiError(410, 'file_gone', '文件已撤回')
    }
    m.add(FILE, PATH)
    await until('failed')
    expect(last()!.error).toMatchObject({ code: 'file_gone' })
    await vi.waitFor(() => expect(disk.parts.size).toBe(0))
  })

  it('正好在换令牌：等一下用新的再取；一直换不成的当作中断，不当作失败', async () => {
    const { server, disk, waits, m, last, until } = setup()
    const expired = new ApiError(401, 'unauthorized', '')
    let n = 1
    server.before = () => {
      if (n-- > 0) throw expired
    }
    m.add(FILE, PATH)
    await until('done')
    expect(waits).toEqual([1000])
    n = Infinity
    m.add(FILE, `${PATH}2`)
    await until('interrupted')
    expect([disk.parts.size, interruptReason(last()!)]).toEqual([1, '服务器出错'])
  })

  it.each([
    [new ApiError(500, 'internal', ''), '服务器一直出错，请稍后重试；还不行请联系管理员'],
    [new IncompleteError('没有收全'), '几次都没有取到完整的内容，文件可能已损坏，请联系管理员'],
  ])('取内容时 %s：停在中断，不说成网络问题；同一处连着三轮都这样才算失败，中间断过网的重新数', async (fault, text) => {
    const { server, m, seen, last, until } = setup()
    const failAt4 = (e: Error) => (server.before = (begin) => {
      if (begin === 4) throw e
    })
    const stops = (n: number) => vi.waitFor(() => expect(seen.filter((s) => s.phase === 'interrupted')).toHaveLength(n))
    failAt4(fault)
    const { id } = m.add(FILE, PATH)
    await stops(1)
    expect(interruptReason(last()!)).toBe('服务器出错')
    m.resume(id)
    await stops(2)
    failAt4(new TypeError('Failed to fetch'))
    m.networkRestored()
    await stops(3)
    expect(interruptReason(last()!)).toBe('网络中断')
    failAt4(fault)
    m.networkRestored()
    await stops(4)
    m.networkRestored()
    await stops(5)
    m.networkRestored()
    await until('failed')
    expect((last()!.error as Error).message).toBe(text)
    server.before = () => undefined
    m.resume(id)
    await until('done')
  })

  it('文件信息一直取不到（服务器 5xx）：多少次都停在中断，不说文件损坏', async () => {
    const { server, m, seen, last, until } = setup()
    const { info } = server.api
    server.api.info = async () => {
      throw new ApiError(500, 'internal', '')
    }
    const { id } = m.add(FILE, PATH)
    for (let n = 1; n <= 5; n++) {
      await vi.waitFor(() => expect(seen.filter((s) => s.phase === 'interrupted')).toHaveLength(n))
      m.resume(id)
    }
    await vi.waitFor(() => expect(seen.filter((s) => s.phase === 'interrupted')).toHaveLength(6))
    expect([interruptReason(last()!), server.parts]).toEqual(['服务器出错', []])
    server.api.info = info
    m.resume(id)
    await until('done')
  })

  it('被限制频率时等一下再试', async () => {
    const { server, waits, m, until } = setup()
    let n = 5
    server.before = () => {
      if (n-- > 0) throw new ApiError(429, 'rate_limited', '')
    }
    m.add(FILE, PATH)
    await until('done')
    expect(waits).toEqual([1000, 1000, 1000, 1000, 1000])
  })

  it('取消：正在取的那一段不再写，临时文件删掉', async () => {
    const { server, disk, m, until } = setup()
    let release = (): void => undefined
    server.before = (begin) => (begin === 4 ? new Promise<void>((r) => (release = r)) : undefined)
    const { id } = m.add(FILE, PATH)
    await vi.waitFor(() => expect(server.parts).toHaveLength(2))
    m.cancel(id)
    release()
    await until('canceled')
    await vi.waitFor(() => expect(disk.parts.size).toBe(0))
    expect(disk.saved.size).toBe(0)
    expect(server.parts).toHaveLength(2)
  })

  it('中断着的也能取消；退出登录时全部取消，不再自己接着下', async () => {
    const { server, disk, m, until } = setup()
    server.before = (begin) => (begin >= 4 ? offline() : undefined)
    const a = m.add(FILE, PATH)
    await until('interrupted')
    m.cancel(a.id)
    await until('canceled')
    await vi.waitFor(() => expect(disk.parts.size).toBe(0))
    m.add(FILE, PATH)
    await until('interrupted')
    m.reset()
    await until('canceled')
    await vi.waitFor(() => expect(disk.parts.size).toBe(0))
    server.parts = []
    m.networkRestored()
    await Promise.resolve()
    expect(server.parts).toEqual([])
  })

  it('同时最多两个，前面的下完再开始后面的', async () => {
    const { server, m, seen, until } = setup()
    const held: Array<() => void> = []
    server.before = (begin) => (begin === 0 ? new Promise<void>((r) => held.push(r)) : undefined)
    const ids = [1, 2, 3].map((n) => m.add(FILE, `${PATH}${n}`).id)
    await vi.waitFor(() => expect(held).toHaveLength(2))
    expect(seen.filter((s) => s.id === ids[2]).map((s) => s.phase)).toEqual(['queued'])
    held[0]!()
    await until('done', ids[0])
    await vi.waitFor(() => expect(held).toHaveLength(3))
    held.forEach((r) => r())
    await until('done', ids[2])
  })

  it('同一个位置（不分大小写）还没下完时算占用', async () => {
    const { server, m, until } = setup()
    server.before = offline
    m.add(FILE, PATH)
    await until('interrupted')
    expect(m.holder(PATH.toUpperCase())).toMatchObject({ fileId: 7, phase: 'interrupted' })
    expect(m.holder('D:\\资料\\别的.zip')).toBeUndefined()
  })

  it('下载途中那里换了文件：不覆盖，记下实际保存的位置；选位置时就有的才换掉', async () => {
    const { server, disk, m, last, until } = setup()
    disk.saved.set(PATH, '同意换掉的')
    server.before = offline
    m.add(FILE, PATH)
    await until('interrupted')
    disk.saved.set(PATH, '用户后来存的')
    server.before = () => undefined
    m.networkRestored()
    await until('done')
    expect(last()!.path).toBe(`${PATH} (2)`)
    expect(disk.saved.get(PATH)).toBe('用户后来存的')
    m.add(FILE, PATH)
    await vi.waitFor(() => expect(last()).toMatchObject({ id: 'dl2', phase: 'done', path: PATH }))
    expect(disk.saved.get(PATH)).toBe('0123456789')
  })

  it('又选了同一个位置、同意替换：换掉那里现在的文件，正在下的也算', async () => {
    const { server, disk, m, last, until } = setup()
    let release = (): void => undefined
    server.before = (begin) => (begin === 4 ? new Promise<void>((r) => (release = r)) : undefined)
    const { id } = m.add(FILE, PATH)
    await vi.waitFor(() => expect(server.parts).toHaveLength(2))
    disk.saved.set(PATH, '后来存的，同意换掉')
    m.retarget(id)
    release()
    await until('done')
    expect([last()!.path, disk.saved.get(PATH)]).toEqual([PATH, '0123456789'])
  })

  /** 第一次下到一半磁盘满了，失败，临时文件留着。 */
  async function failedHalfway() {
    const s = setup()
    s.server.before = (begin) => {
      if (begin === 4) s.disk.writeError = new Error('磁盘空间不够')
    }
    const old = s.m.add(FILE, PATH).id
    await s.until('failed')
    s.disk.writeError = undefined
    s.server.before = () => undefined
    s.server.parts = []
    return { ...s, old }
  }

  it('失败后重下到同一位置：新任务接着旧的临时文件下，旧记录去掉，再点它也没有影响', async () => {
    const { server, disk, m, old, last, until } = await failedHalfway()
    let release = (): void => undefined
    server.before = (begin) => (begin === 4 ? new Promise<void>((r) => (release = r)) : undefined)
    const { id } = m.add(FILE, PATH.toUpperCase().replace('.ZIP', '.zip'))
    expect(last(old)!.phase).toBe('canceled')
    m.cancel(old)
    m.resume(old)
    await vi.waitFor(() => expect(server.parts).toHaveLength(1))
    release()
    await until('done', id)
    expect(last(old)!.phase).toBe('canceled')
    expect([disk.saved.size, disk.parts.size]).toEqual([1, 0])
  })

  it('失败后在同一位置下别的内容：旧的临时文件删掉', async () => {
    const { server, disk, m, until } = await failedHalfway()
    expect([...disk.parts.values()]).toEqual(['0123'])
    server.content = 'abcdef'
    const { id } = m.add({ ...FILE, id: 8 }, PATH)
    await until('done', id)
    expect(server.parts).toEqual(['0-4', '4-6'])
    expect(disk.parts.size).toBe(0)
  })

  it('取消、退出登录后还在收尾的仍占着位置，收完才让出来', async () => {
    const { disk, m, until } = setup()
    let release = (): void => undefined
    const gate = () => new Promise<void>((r) => (release = r))
    const { finish, discard } = disk
    // 退出登录时正在核对
    disk.finish = async (...a) => gate().then(() => finish(...a))
    m.add(FILE, PATH)
    await until('checking')
    m.reset()
    expect(m.holder(PATH)?.phase).toBe('canceled')
    release()
    await vi.waitFor(() => expect(m.holder(PATH)).toBeUndefined())
    // 中断后取消，正在删临时文件
    disk.finish = finish
    const { m: m2, server: s2, disk: d2, until: u2 } = setup()
    d2.discard = async (...a) => gate().then(() => discard(...a))
    s2.before = offline
    const { id } = m2.add(FILE, PATH)
    await u2('interrupted')
    m2.cancel(id)
    expect(m2.holder(PATH)?.phase).toBe('canceled')
    release()
    await vi.waitFor(() => expect(m2.holder(PATH)).toBeUndefined())
  })

  it('请求一直没有回来时取消：不等它，位置马上让出来', async () => {
    const { server, m } = setup()
    server.api.info = () => new Promise(() => undefined)
    m.cancel(m.add(FILE, PATH).id)
    await vi.waitFor(() => expect(m.holder(PATH)).toBeUndefined())
  })

  it('核对不上、正在删临时文件时取消：记录不再出现', async () => {
    const { disk, m, seen, until } = setup()
    disk.corrupt = true
    let release = (): void => undefined
    disk.discard = () => new Promise<void>((r) => (release = r))
    m.add(FILE, PATH)
    await until('checking')
    await vi.waitFor(() => expect(disk.parts.size).toBe(0))
    await new Promise((r) => setTimeout(r, 0))
    m.reset()
    release()
    await vi.waitFor(() => expect(m.holder(PATH)).toBeUndefined())
    expect(seen.at(-1)!.phase).toBe('canceled')
  })
})
