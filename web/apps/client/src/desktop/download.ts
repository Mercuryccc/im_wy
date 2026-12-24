/**
 * 桌面端下载（「截图、标注与桌面端文件集成」）：下载时弹“另存为”，起始位置是设置里的文件默认保存位置。
 * 选好位置后申请一次性票据，向 Rust 登记“票据 → 保存路径”，再用票据地址触发 WebView 下载；
 * Rust 把文件写到选好的位置（不弹 WebView2 自己的下载条），结束时发 download://finished，这里转给 downloadSettled。
 */
import { im } from '../client'
import { toast } from '../im/notify'
import { prefs } from '../im/prefs'
import { desktopHooks, downloadSettled, saveUrl } from '../im/transfers'
import { invoke, listen } from './bridge'

interface Finished {
  key: string
  path?: string | null
  success: boolean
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

/** 下载的键：票据地址里的 ticket 参数（与 Rust 的 key_of 相同）。 */
export function downloadKey(url: string): string {
  return new URL(url).searchParams.get('ticket') ?? url
}

/** desktopHooks.saveFile：选位置 → 申请票据 → 登记 → 开始下载；用户取消时返回 undefined。 */
export async function saveFile(file: { id: number; name: string; size: number }): Promise<string | undefined> {
  const path = await invoke<string | null>('save_dialog', { name: file.name, dir: await saveDir() })
  if (!path) return undefined
  const ticket = await im.files.downloadTicket(file.id)
  const url = new URL(im.rest.resolveUrl(ticket.url), location.href).href
  await invoke<void>('download_expect', { url, path })
  saveUrl(url, file.name)
  return downloadKey(url)
}

/** 直连收文件：选保存位置；取消时返回 undefined。 */
export async function pickSavePath(name: string): Promise<string | undefined> {
  return (await invoke<string | null>('save_dialog', { name, dir: await saveDir() })) ?? undefined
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
export async function installDownloads(): Promise<void> {
  desktopHooks.saveFile = saveFile
  await listen<Finished>('download://finished', (p) => downloadSettled(p.key, p.success, p.path ?? undefined))
}
