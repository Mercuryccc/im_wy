// @vitest-environment node
// 桌面端桥和按路径上传：用假的 window.__TAURI_INTERNALS__ 代替 Tauri，命令由测试给出结果。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { UploadRecord } from '@im/core'
import { im } from '../../client'
import { toasts } from '../../im/notify'
import { desktopHooks, resetTransfers, transferPanelOpen, uploads } from '../../im/transfers'
import { Channel, DesktopError, invoke, isDesktop, listen } from '../bridge'
import { forgetAccount, hashPath, installFileHooks, pathSource, restoreUploads, sendPaths, type PathStat } from '../files'

vi.mock('../../client', () => ({
  im: {
    state: 'online',
    rest: { resolveUrl: (p: string) => `https://im.example:8443${p}` },
    files: {
      policy: vi.fn(),
      createUpload: vi.fn(),
      getUpload: vi.fn(),
      cancelUpload: vi.fn(),
    },
  },
}))

const api = vi.mocked(im.files)

type Args = Record<string, unknown>
let handlers: Record<string, (args: Args) => unknown>
let calls: Array<[string, Args]>
const callbacks = new Map<number, (data: unknown) => void>()
let nextCallback = 1

const internals = {
  // 与 Tauri 一样把参数按 JSON 序列化（Channel 变成 __CHANNEL__:id）
  invoke: async (cmd: string, args: Args = {}) => {
    const sent = JSON.parse(JSON.stringify(args)) as Args
    calls.push([cmd, sent])
    const h = handlers[cmd]
    if (!h) throw `没有命令 ${cmd}`
    return h(sent)
  },
  transformCallback: (cb: (data: unknown) => void) => {
    const id = nextCallback++
    callbacks.set(id, cb)
    return id
  },
  unregisterCallback: (id: number) => void callbacks.delete(id),
}

function channelOf(value: unknown): (data: unknown) => void {
  const id = Number(String(value).replace('__CHANNEL__:', ''))
  const cb = callbacks.get(id)
  if (!cb) throw new Error(`没有通道 ${String(value)}`)
  return cb
}

function called(cmd: string): Args[] {
  return calls.filter(([c]) => c === cmd).map(([, a]) => a)
}

function lastToast(): string | undefined {
  return toasts.value.at(-1)?.text
}

const flush = () => new Promise((r) => setTimeout(r, 0))

beforeEach(() => {
  handlers = {}
  calls = []
  callbacks.clear()
  vi.stubGlobal('window', { __TAURI_INTERNALS__: internals, devicePixelRatio: 1.5 })
  vi.stubGlobal('location', { href: 'https://im.example:8443/' })
  for (const fn of Object.values(api)) fn.mockReset()
  api.policy.mockRejectedValue(new Error('离线'))
  // 恢复的任务会去查上传会话；测试只看恢复本身，不让它往下跑
  api.getUpload.mockReturnValue(new Promise(() => {}))
  api.createUpload.mockReturnValue(new Promise(() => {}))
  api.cancelUpload.mockResolvedValue(undefined)
  installFileHooks()
})

afterEach(() => {
  forgetAccount()
  resetTransfers()
  delete desktopHooks.hashPath
  delete desktopHooks.journal
  vi.unstubAllGlobals()
})

describe('桥', () => {
  it('能认出桌面端；Rust 返回的错误字符串包成 Error', async () => {
    expect(isDesktop()).toBe(true)
    handlers.boom = () => {
      throw '磁盘满了'
    }
    await expect(invoke('boom')).rejects.toBeInstanceOf(DesktopError)
    await expect(invoke('boom')).rejects.toThrow('磁盘满了')
  })

  it('listen 订阅事件、收 payload，退订时通知 Rust', async () => {
    handlers['plugin:event|listen'] = () => 42
    handlers['plugin:event|unlisten'] = () => undefined
    const got: unknown[] = []
    const off = await listen<{ paths: string[] }>('tauri://drag-drop', (p) => got.push(p))
    const [args] = called('plugin:event|listen')
    expect(args).toMatchObject({ event: 'tauri://drag-drop', target: { kind: 'Any' } })
    channelOf(args!.handler)({ event: 'tauri://drag-drop', id: 42, payload: { paths: ['D:\\a.txt'] } })
    expect(got).toEqual([{ paths: ['D:\\a.txt'] }])
    off()
    expect(called('plugin:event|unlisten')).toEqual([{ event: 'tauri://drag-drop', eventId: 42 }])
  })

  it('Channel 序列化成 __CHANNEL__:id，收到结束标记后不再收', () => {
    const got: number[] = []
    const ch = new Channel<number>((n) => got.push(n))
    expect(JSON.stringify({ ch })).toBe(`{"ch":"__CHANNEL__:${ch.id}"}`)
    const cb = callbacks.get(ch.id)!
    cb({ message: 1, index: 0 })
    cb({ message: 2, index: 1 })
    cb({ end: true, index: 2 })
    cb({ message: 3, index: 3 })
    expect(got).toEqual([1, 2])
    expect(callbacks.has(ch.id)).toBe(false)
  })
})

describe('按本机路径上传', () => {
  const stat: PathStat = { name: '巡检.bin', size: 10, modified: 1_700_000_000_000, dir: false }

  it('pathSource 按区段向 Rust 读文件', async () => {
    handlers.file_read = ({ start, end }) => new Uint8Array([Number(start), Number(end)]).buffer
    const src = pathSource('D:\\资料\\巡检.bin', stat)
    expect(src).toMatchObject({ name: '巡检.bin', size: 10, lastModified: stat.modified, path: 'D:\\资料\\巡检.bin' })
    const buf = await src.slice(4, 8)
    expect([...new Uint8Array(buf)]).toEqual([4, 8])
    expect(called('file_read')).toEqual([{ path: 'D:\\资料\\巡检.bin', start: 4, end: 8 }])
  })

  it('hashPath：进度从通道推回，结果原样返回', async () => {
    handlers.file_hash = (args) => {
      const progress = channelOf(args.onProgress)
      progress({ message: 4, index: 0 })
      progress({ message: 10, index: 1 })
      return 'ab'.repeat(32)
    }
    const seen: Array<[number, number]> = []
    const hex = await hashPath(pathSource('D:\\x.bin', stat), { onProgress: (d, t) => seen.push([d, t]) })
    expect(hex).toBe('ab'.repeat(32))
    expect(seen).toEqual([
      [4, 10],
      [10, 10],
    ])
  })

  it('hashPath：取消时通知 Rust 停下，按取消处理', async () => {
    let reject: (e: unknown) => void = () => {}
    handlers.file_hash = () => new Promise((_, rj) => (reject = rj))
    handlers.file_hash_cancel = () => reject('已取消')
    const ctrl = new AbortController()
    const p = hashPath(pathSource('D:\\x.bin', stat), { signal: ctrl.signal })
    await flush()
    ctrl.abort()
    await expect(p).rejects.toMatchObject({ name: 'AbortError' })
    const job = called('file_hash')[0]!.job
    expect(called('file_hash_cancel')).toEqual([{ job }])
  })

  it('sendPaths：读不到的提示、文件夹不发，其余加入上传队列', async () => {
    handlers.file_stat = ({ path }) => {
      if (path === 'D:\\丢了.txt') throw '找不到文件'
      if (path === 'D:\\目录') return { ...stat, name: '目录', dir: true }
      return { ...stat, name: String(path).split('\\').pop() }
    }
    handlers.file_hash = () => new Promise(() => {})
    const n = await sendPaths(7, ['D:\\丢了.txt', 'D:\\目录', 'D:\\报告.pdf'])
    expect(n).toBe(1)
    expect(toasts.value.map((t) => t.text)).toEqual(
      expect.arrayContaining(['D:\\丢了.txt：读不到这个文件', '不能直接发送文件夹，请先压缩成一个文件再发送']),
    )
    const [task] = uploads.list()
    expect(task).toMatchObject({ name: '报告.pdf', meta: { convId: 7, kind: 'file' } })
    expect(transferPanelOpen.value).toBe(true)
  })
})

describe('上传记录与重启后续传', () => {
  function record(taskId: string, extra: Partial<UploadRecord> = {}): UploadRecord {
    return {
      taskId,
      name: `${taskId}.bin`,
      size: 10,
      lastModified: 1_700_000_000_000,
      path: `D:\\资料\\${taskId}.bin`,
      sha256: 'cd'.repeat(32),
      target: { purpose: 'chat', conv_id: 7 },
      uploadId: `u-${taskId}`,
      meta: { convId: 7, kind: 'file' },
      createdAt: 1,
      ...extra,
    }
  }

  it('没登录或没有本机路径的上传不写记录；登录后按账号写', async () => {
    handlers.upload_journal_save = () => undefined
    handlers.upload_journal_list = () => []
    await desktopHooks.journal!.save(record('t1'))
    expect(called('upload_journal_save')).toEqual([])
    await restoreUploads(9)
    await desktopHooks.journal!.save(record('t1', { path: undefined }))
    await desktopHooks.journal!.save(record('t2'))
    const saves = called('upload_journal_save')
    expect(saves).toHaveLength(1)
    expect(saves[0]).toMatchObject({ account: 'im.example:8443#9', record: { taskId: 't2' } })
  })

  it('文件没变就接着传；改过或找不到的丢掉记录、取消上传会话并提示', async () => {
    handlers.upload_journal_list = () => [record('same'), record('changed'), record('gone')]
    handlers.upload_journal_remove = () => undefined
    handlers.file_stat = ({ path }) => {
      if (String(path).includes('gone')) throw '找不到文件'
      const size = String(path).includes('changed') ? 11 : 10
      return { name: 'x.bin', size, modified: 1_700_000_000_000, dir: false }
    }
    const n = await restoreUploads(9)
    expect(n).toBe(1)
    expect(uploads.get('same')).toBeDefined()
    expect(uploads.get('changed')).toBeUndefined()
    expect(called('upload_journal_remove').map((a) => a.taskId).sort()).toEqual(['changed', 'gone'])
    expect(api.cancelUpload.mock.calls.map(([id]) => id).sort()).toEqual(['u-changed', 'u-gone'])
    expect(lastToast()).toBe('2 个文件已改动或找不到，没有继续上传')
    expect(transferPanelOpen.value).toBe(true)
  })

  it('读不到记录时什么也不做', async () => {
    handlers.upload_journal_list = () => {
      throw '找不到应用数据目录'
    }
    expect(await restoreUploads(9)).toBe(0)
    expect(uploads.list()).toEqual([])
  })
})
