// @vitest-environment node
// 桌面端下载：选保存位置 → 申请票据 → 登记 → 触发下载；下载结束的事件更新卡片和传输列表。
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { im } from '../../client'
import { toasts } from '../../im/notify'
import { prefs } from '../../im/prefs'
import { desktopHooks, downloadFile, downloadRecords, isDownloaded, resetTransfers, savedPathOf } from '../../im/transfers'
import { downloadKey, installDownloads, pickSaveDir, revealFile, saveDir } from '../download'
import { fakeTauri } from './fake-tauri'

vi.mock('../../client', () => ({
  im: {
    state: 'online',
    rest: { resolveUrl: (p: string) => `https://im.example:8443/api/v1${p}` },
    files: { downloadTicket: vi.fn() },
  },
}))

const api = vi.mocked(im.files)
const tauri = fakeTauri()
const clicked: string[] = []

const file = { id: 42, name: '机房改造方案.zip', size: 1600 }
const flush = () => new Promise((r) => setTimeout(r, 0))

beforeEach(async () => {
  tauri.reset()
  clicked.length = 0
  vi.stubGlobal('window', { __TAURI_INTERNALS__: tauri.internals })
  vi.stubGlobal('location', { href: 'http://127.0.0.1:5173/' })
  // 触发下载用的隐藏链接：记下点了哪个地址
  vi.stubGlobal('document', {
    createElement: () => {
      const a = { href: '', style: {}, click: () => clicked.push(a.href), remove: () => undefined }
      return a
    },
    body: { appendChild: () => undefined },
  })
  api.downloadTicket.mockReset()
  api.downloadTicket.mockResolvedValue({ ticket: 'dt_7', url: '/files/42/download?ticket=dt_7', expires_in: 60 } as never)
  tauri.handlers.default_save_dir = () => 'C:\\Users\\a\\Downloads\\IM 文件'
  prefs.saveDir = ''
  await installDownloads()
})

afterEach(() => {
  resetTransfers()
  delete desktopHooks.saveFile
  vi.unstubAllGlobals()
})

describe('桌面端下载', () => {
  it('选好位置后申请票据、登记保存路径、触发下载；结束后显示已下载到本机和已接收', async () => {
    tauri.handlers.save_dialog = () => 'D:\\资料\\机房改造方案.zip'
    tauri.handlers.download_expect = () => undefined
    expect(await downloadFile(file)).toBe(true)

    expect(tauri.called('save_dialog')).toEqual([{ name: '机房改造方案.zip', dir: 'C:\\Users\\a\\Downloads\\IM 文件' }])
    const url = 'https://im.example:8443/api/v1/files/42/download?ticket=dt_7'
    expect(tauri.called('download_expect')).toEqual([{ url, path: 'D:\\资料\\机房改造方案.zip' }])
    expect(clicked).toEqual([url])
    expect(isDownloaded(42)).toBe(true)
    expect(downloadRecords.value[0]).toMatchObject({ key: 'dt_7', fileId: 42, state: 'saving' })

    tauri.emit('download://finished', { key: 'dt_7', path: 'D:\\资料\\机房改造方案.zip', success: true })
    expect(savedPathOf(42)).toBe('D:\\资料\\机房改造方案.zip')
    expect(downloadRecords.value[0]).toMatchObject({ key: 'dt_7', state: 'saved' })
  })

  it('“另存为”点了取消：不申请票据，也不记下载', async () => {
    tauri.handlers.save_dialog = () => null
    expect(await downloadFile(file)).toBe(false)
    expect(api.downloadTicket).not.toHaveBeenCalled()
    expect(downloadRecords.value).toEqual([])
  })

  it('下载失败：卡片回到未下载并提示', async () => {
    tauri.handlers.save_dialog = () => 'D:\\a.zip'
    tauri.handlers.download_expect = () => undefined
    await downloadFile(file)
    tauri.emit('download://finished', { key: 'dt_7', path: null, success: false })
    expect(isDownloaded(42)).toBe(false)
    expect(savedPathOf(42)).toBeUndefined()
    expect(downloadRecords.value[0]).toMatchObject({ state: 'failed' })
    expect(toasts.value.at(-1)?.text).toBe('机房改造方案.zip 下载失败，请重试')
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

  it('下载的键取票据参数，与 Rust 一致', () => {
    expect(downloadKey('https://im.example/api/v1/files/1/download?ticket=dt_a%2B1')).toBe('dt_a+1')
    expect(downloadKey('https://im.example/a.txt')).toBe('https://im.example/a.txt')
  })
})
