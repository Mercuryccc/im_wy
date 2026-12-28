/**
 * 桌面端下载（「截图、标注与桌面端文件集成」）：下载时弹“另存为”，起始位置是设置里的文件默认保存位置。
 * 选好位置后由 @im/core 的 DownloadManager 带登录令牌分段取，交给 Rust 写进旁边的临时文件（partial.rs），
 * 断开后接着下，下完核对大小和 SHA-256 才改成选好的名字。
 */
import { DownloadManager, plainName, type DownloadSink } from '@im/core'
import { im } from '../client'
import { toast } from '../im/notify'
import { prefs } from '../im/prefs'
import { desktopHooks, downloadChanged } from '../im/transfers'
import { invoke } from './bridge'

/** download_write 的参数按原始字节发：4 字节头的长度（小端）、JSON 头、内容。 */
export function writeBody(head: { path: string; sha256: string; offset: number }, data: ArrayBuffer): Uint8Array {
  const json = new TextEncoder().encode(JSON.stringify(head))
  const body = new Uint8Array(4 + json.length + data.byteLength)
  new DataView(body.buffer).setUint32(0, json.length, true)
  body.set(json, 4)
  body.set(new Uint8Array(data), 4 + json.length)
  return body
}

const sink: DownloadSink = {
  target: (path) => invoke<string | null>('download_target', { path }),
  open: (path, sha256, size) => invoke<number>('download_open', { path, sha256, size }),
  write: (path, sha256, offset, data) => invoke<void>('download_write', writeBody({ path, sha256, offset }, data)),
  finish: (path, sha256, size, replace) => invoke<string | null>('download_finish', { path, sha256, size, replace }),
  discard: (path, sha256) => invoke<void>('download_discard', { path, sha256 }),
}

let defaultDir: Promise<string> | undefined

/** 系统“下载”文件夹下的 IM 文件（设置里没改过保存位置时用）；取不到时为空，对话框用上次的位置。 */
export function defaultSaveDir(): Promise<string> {
  defaultDir ??= invoke<string>('default_save_dir').catch(() => '')
  return defaultDir
}

/** 现在的文件默认保存位置。 */
export async function saveDir(): Promise<string> {
  return prefs.saveDir || defaultSaveDir()
}

/** 选保存位置（下载、直连收文件）；取消时返回 undefined，对话框开着时退出登录、换了人的也不算。 */
export async function pickSavePath(name: string): Promise<string | undefined> {
  const who = im.user?.id
  const path = await invoke<string | null>('save_dialog', { name: plainName(name), dir: await saveDir() })
  return im.user?.id === who ? (path ?? undefined) : undefined
}

/** 打开所在文件夹并选中文件；文件已被移动或删除时提示。 */
export async function revealFile(path: string): Promise<void> {
  try {
    await invoke<void>('reveal_path', { path })
  } catch (e) {
    toast(e instanceof Error && e.message ? e.message : '打开所在文件夹失败', 'warn', 4000)
  }
}

/** 设置里“更改”文件默认保存位置：系统的选择文件夹对话框；取消时返回 undefined。 */
export async function pickSaveDir(): Promise<string | undefined> {
  return (await invoke<string | null>('pick_folder', { start: await saveDir() })) ?? undefined
}

/** 桌面端启动时调用一次。 */
export function installDownloads(): void {
  const downloads = new DownloadManager({ api: im.files, sink })
  downloads.onChange(downloadChanged)
  desktopHooks.pickSave = pickSavePath
  desktopHooks.downloads = downloads
}
