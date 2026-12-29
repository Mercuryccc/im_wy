// @vitest-environment node
// 桌面端下载：选保存位置 → 带登录令牌分段取 → 交给 Rust 写临时文件 → 核对改名；断开后接着下。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '@im/core'
import { im } from '../../client'
import { dismissToast, toasts } from '../../im/notify'
import { prefs } from '../../im/prefs'
import {
  cancelDownload, desktopHooks, downloadFile, downloadRecords, isDownloaded, isInterrupted, networkRestored, resetTransfers, resumeDownload,
  savedPathOf, savePathTaken, transferPanelOpen, transferPanelReachable,
} from '../../im/transfers'
import { installDownloads, pickSaveDir, revealFile, saveDir, writeBody } from '../download'
import { fakeTauri } from './fake-tauri'

vi.mock('../../client', () => ({
  im: { state: 'online', user: { id: 9 }, files: { downloadTicket: vi.fn(), info: vi.fn(), downloadPart: vi.fn() } },
}))

const api = vi.mocked(im.files)
const tauri = fakeTauri()

const MB = 1024 * 1024
const PATH = 'D:\\资料\\机房改造方案.zip'
const file = { id: 42, name: '机房改造方案.zip', size: 20 * MB }
const dismissAll = () => toasts.value.forEach((t) => dismissToast(t.id))
const flush = () => new Promise((r) => setTimeout(r, 0))
const phase = () => downloadRecords.value[0]?.job?.phase
/** Rust 那边已经写下多少；写了哪些段。 */
let onDisk = 0
let writes: Array<{ path: string; sha256: string; offset: number; bytes: number }> = []

beforeEach(() => {
  vi.useRealTimers()
  tauri.reset()
  onDisk = 0
  writes = []
  // 假 Tauri 把参数转成 JSON，原始字节在这里先拆开
  const invoke = async (cmd: string, args?: Record<string, unknown> | Uint8Array) => {
    if (!(args instanceof Uint8Array)) return tauri.internals.invoke(cmd, args)
    const len = new DataView(args.buffer).getUint32(0, true)
    const head = JSON.parse(new TextDecoder().decode(args.subarray(4, 4 + len)))
    return tauri.internals.invoke(cmd, { ...head, bytes: args.length - 4 - len })
  }
  vi.stubGlobal('window', { __TAURI_INTERNALS__: { ...tauri.internals, invoke } })
  api.info.mockReset().mockResolvedValue({ size: file.size, sha256: 'ab' } as never)
  api.downloadPart.mockReset().mockImplementation(async (_id, begin, end) => new ArrayBuffer(end - begin))
  api.downloadTicket.mockReset()
  Object.assign(tauri.handlers, {
    default_save_dir: () => 'C:\\Users\\a\\Downloads\\IM 文件',
    save_dialog: () => PATH,
    download_open: () => onDisk,
    download_write: (w: never) => void writes.push(w),
    download_target: () => null,
    download_finish: () => PATH,
    download_discard: () => null,
  })
  prefs.saveDir = ''
  installDownloads()
})

afterEach(() => {
  resetTransfers()
  delete desktopHooks.downloads
  delete desktopHooks.pickSave
  vi.unstubAllGlobals()
})

describe('桌面端下载', () => {
  it('建议的文件名里去掉改变显示方向的控制符', async () => {
    tauri.handlers.save_dialog = () => null
    await downloadFile({ ...file, name: '工资表\u202excod.exe' })
    expect(tauri.called('save_dialog')).toMatchObject([{ name: '工资表xcod.exe' }])
    // 选好位置后，下载列表里也是去掉的
    tauri.handlers.save_dialog = () => 'D:\\资料\\表.exe'
    await downloadFile({ ...file, name: '工资表\u202excod.exe' })
    expect(downloadRecords.value.map((r) => r.name)).toEqual(['工资表xcod.exe'])
  })

  it('选好位置后分段取、写进临时文件；核对过才显示已下载到本机', async () => {
    let finish = (_path: string): void => undefined
    const other = 'D:\\资料\\机房改造方案 (2).zip'
    tauri.handlers.download_target = () => '原来那份'
    tauri.handlers.download_finish = () => new Promise((r) => (finish = r))
    expect(await downloadFile(file)).toBe(true)
    expect(tauri.called('save_dialog')).toEqual([{ name: '机房改造方案.zip', dir: 'C:\\Users\\a\\Downloads\\IM 文件' }])
    await vi.waitFor(() => expect(phase()).toBe('checking'))
    expect(tauri.called('download_open')).toEqual([{ path: PATH, sha256: 'ab', size: file.size }])
    const head = { path: PATH, sha256: 'ab' }
    expect(writes).toEqual([
      { ...head, offset: 0, bytes: 8 * MB }, { ...head, offset: 8 * MB, bytes: 8 * MB }, { ...head, offset: 16 * MB, bytes: 4 * MB },
    ])
    expect(api.downloadTicket).not.toHaveBeenCalled() // 票据只能用一次，断了没法接着下
    expect(isDownloaded(42)).toBe(true)
    expect(savedPathOf(42)).toBeUndefined()
    expect(tauri.called('download_finish')).toEqual([{ ...head, size: file.size, replace: '原来那份' }])
    finish(other)
    await vi.waitFor(() => expect(savedPathOf(42)).toBe(other)) // “打开所在文件夹”用实际保存的位置
    expect(toasts.value.at(-1)?.text).toBe('原来的位置已有别的文件，已存成“机房改造方案 (2).zip”')
    expect(downloadRecords.value).toMatchObject([{ fileId: 42, name: '机房改造方案 (2).zip', job: { phase: 'done', received: file.size } }])
  })

  it('网络断开后停下，恢复后从写下的地方接着下，用户不用再选位置', async () => {
    vi.useFakeTimers()
    api.downloadPart.mockImplementation(async (_id, begin, end) => {
      if (begin) throw new TypeError('Failed to fetch')
      return new ArrayBuffer(end - begin)
    })
    await downloadFile(file)
    await vi.advanceTimersByTimeAsync(8000)
    expect(phase()).toBe('interrupted')
    expect([isDownloaded(42), isInterrupted(42)]).toEqual([true, true])
    const told = () => toasts.value.filter((t) => t.text === '机房改造方案.zip：网络中断，恢复后自动继续').length
    expect(told()).toBe(1)
    resumeDownload(downloadRecords.value[0]!.key)
    await vi.advanceTimersByTimeAsync(2000)
    onDisk = 8 * MB
    dismissAll()
    await vi.advanceTimersByTimeAsync(6000)
    expect([phase(), told()]).toEqual(['interrupted', 0]) // 没有新进展，不再弹
    onDisk = 8 * MB
    writes = []
    api.downloadPart.mockImplementation(async (_id, begin, end) => new ArrayBuffer(end - begin))
    networkRestored()
    await vi.advanceTimersByTimeAsync(0)
    expect(phase()).toBe('done')
    expect(writes.map((w) => w.offset)).toEqual([8 * MB, 16 * MB])
    expect(tauri.called('save_dialog')).toHaveLength(1)
  })

  it('“另存为”点了取消：不取文件，也不记下载', async () => {
    tauri.handlers.save_dialog = () => null
    expect(await downloadFile(file)).toBe(false)
    expect(api.info).not.toHaveBeenCalled()
    expect(downloadRecords.value).toEqual([])
  })

  it('磁盘满：卡片回到未下载，提示 Rust 给的原因；重试后接着下', async () => {
    tauri.handlers.download_write = () => {
      throw '磁盘空间不够，清出空间后再重试'
    }
    await downloadFile(file)
    await vi.waitFor(() => expect(phase()).toBe('failed'))
    expect(isDownloaded(42)).toBe(false)
    expect(toasts.value.at(-1)?.text).toBe('机房改造方案.zip：磁盘空间不够，清出空间后再重试')
    tauri.handlers.download_write = () => null
    resumeDownload(downloadRecords.value[0]!.key)
    await vi.waitFor(() => expect(savedPathOf(42)).toBe(PATH))
    expect(downloadRecords.value).toHaveLength(1)
  })

  it('文件撤回了：说明原因，删掉临时文件', async () => {
    api.downloadPart.mockRejectedValue(new ApiError(410, 'file_gone', ''))
    await downloadFile(file)
    await vi.waitFor(() => expect(phase()).toBe('failed'))
    expect(toasts.value.at(-1)?.text).toBe('机房改造方案.zip：文件已撤回或已过保留期')
    expect(tauri.called('download_discard')).toEqual([{ path: PATH, sha256: 'ab' }])
  })

  it('取消、退出登录：删掉临时文件，列表里不再显示', async () => {
    api.downloadPart.mockImplementation(() => new Promise(() => undefined))
    for (const stop of [() => cancelDownload(downloadRecords.value[0]!.key), resetTransfers]) {
      await downloadFile(file)
      await vi.waitFor(() => expect(api.downloadPart).toHaveBeenCalled())
      stop()
      expect(downloadRecords.value).toEqual([])
      expect(isDownloaded(42)).toBe(false)
      await vi.waitFor(() => expect(savePathTaken(PATH)).toBe(false))
      api.downloadPart.mockClear()
    }
  })

  it('服务器出错时不说成网络问题', async () => {
    vi.useFakeTimers()
    api.info.mockRejectedValue(new ApiError(500, 'internal', ''))
    await downloadFile(file)
    await vi.advanceTimersByTimeAsync(8000)
    expect(toasts.value.at(-1)?.text).toBe('机房改造方案.zip：服务器出错，下载已暂停，可以在传输列表里继续')
  })

  it('停在同一处，原因变了再提示一次；又点同一个文件接着下的也重新提示，换掉那里现在的文件', async () => {
    vi.useFakeTimers()
    dismissAll()
    const stop = async (e: Error, again: () => unknown) => {
      api.downloadPart.mockRejectedValue(e)
      await again()
      await vi.advanceTimersByTimeAsync(8000)
      const told = toasts.value.map((t) => t.text.split('：')[1]!.split('，')[0])
      dismissAll()
      return told
    }
    const resume = () => resumeDownload(downloadRecords.value[0]!.key)
    const offline = new TypeError('Failed to fetch')
    expect(await stop(offline, () => downloadFile(file))).toEqual(['网络中断'])
    expect(await stop(new ApiError(503, 'internal', ''), resume)).toEqual(['服务器出错'])
    expect(await stop(new ApiError(401, 'unauthorized', ''), resume)).toEqual([])
    tauri.handlers.download_target = () => '同意换掉的'
    transferPanelReachable.value = true
    expect(await stop(new ApiError(401, 'unauthorized', ''), () => downloadFile(file))).toEqual(['服务器出错'])
    transferPanelReachable.value = false
    api.downloadPart.mockImplementation(async (_id, begin, end) => new ArrayBuffer(end - begin))
    resume()
    await vi.advanceTimersByTimeAsync(0)
    expect(tauri.called('download_finish')).toMatchObject([{ replace: '同意换掉的' }])
  })

  it('开始后展开传输列表；在别的页面看不到它，说一声在哪里', async () => {
    api.downloadPart.mockImplementation(() => new Promise(() => undefined))
    transferPanelReachable.value = true
    dismissAll()
    await downloadFile(file)
    expect([transferPanelOpen.value, toasts.value.length]).toEqual([true, 0])
    resetTransfers()
    transferPanelReachable.value = false
    tauri.handlers.save_dialog = () => 'D:\\另一个.zip'
    await downloadFile(file)
    expect(toasts.value.at(-1)?.text).toBe('已开始下载，进度在会话右侧的传输列表里')
  })

  it('中断后又点同一个文件、选同一位置：接着下，不用换名', async () => {
    vi.useFakeTimers()
    api.downloadPart.mockRejectedValue(new TypeError('Failed to fetch'))
    await downloadFile(file)
    await vi.advanceTimersByTimeAsync(8000)
    expect(phase()).toBe('interrupted')
    api.downloadPart.mockImplementation(async (_id, begin, end) => new ArrayBuffer(end - begin))
    transferPanelOpen.value = false
    expect(await downloadFile(file)).toBe(true)
    expect(transferPanelOpen.value).toBe(true)
    await vi.advanceTimersByTimeAsync(0)
    expect(downloadRecords.value).toMatchObject([{ job: { phase: 'done' } }])
  })

  it('“另存为”开着时退出、换了人：不下载，也不留记录', async () => {
    let pick = (_path: string): void => undefined
    tauri.handlers.save_dialog = () => new Promise((r) => (pick = r))
    const started = downloadFile(file)
    await vi.waitFor(() => expect(tauri.called('save_dialog')).toHaveLength(1))
    Object.assign(im, { user: { id: 21 } })
    pick(PATH)
    expect(await started).toBe(false)
    expect(downloadRecords.value).toEqual([])
    Object.assign(im, { user: { id: 9 } })
  })

  it('同一个位置还在下载时不能再选它，直连收文件也一样', async () => {
    api.downloadPart.mockImplementation(() => new Promise(() => undefined))
    await downloadFile(file)
    expect(savePathTaken(PATH.toLowerCase())).toBe(true)
    expect(savePathTaken('D:\\别的.zip')).toBe(false)
    expect(await downloadFile({ ...file, id: 43 })).toBe(false)
    expect(toasts.value.at(-1)?.text).toBe('这个位置正有文件在下载，请换一个文件名')
    expect(downloadRecords.value).toHaveLength(1)
  })

  it('保存位置：设置里改过的优先；更改时从现在的位置开始选', async () => {
    expect(await saveDir()).toBe('C:\\Users\\a\\Downloads\\IM 文件')
    prefs.saveDir = 'E:\\共享'
    expect(await saveDir()).toBe('E:\\共享')
    tauri.handlers.pick_folder = () => 'F:\\新位置'
    expect(await pickSaveDir()).toBe('F:\\新位置')
    expect(tauri.called('pick_folder')).toEqual([{ start: 'E:\\共享' }])
    tauri.handlers.pick_folder = () => null
    expect(await pickSaveDir()).toBeUndefined()
  })

  it('打开所在文件夹：文件不在了就提示 Rust 给的原因', async () => {
    tauri.handlers.reveal_path = () => {
      throw '文件已被移动或删除'
    }
    await revealFile('D:\\a.zip')
    await flush()
    expect(tauri.called('reveal_path')).toEqual([{ path: 'D:\\a.zip' }])
    expect(toasts.value.at(-1)?.text).toBe('文件已被移动或删除')
  })

  it('写临时文件的请求：头的长度、头、内容', () => {
    const body = writeBody({ path: 'D:\\资料.zip', sha256: 'ab', offset: 7 }, new Uint8Array([0, 255, 1]).buffer)
    const len = new DataView(body.buffer).getUint32(0, true)
    expect(JSON.parse(new TextDecoder().decode(body.subarray(4, 4 + len)))).toEqual({ path: 'D:\\资料.zip', sha256: 'ab', offset: 7 })
    expect([...body.subarray(4 + len)]).toEqual([0, 255, 1])
  })
})
