/**
 * 桌面端文件集成（「截图、标注与桌面端文件集成」）：按本机路径上传，客户端重启后继续上传。
 *
 * - 选文件（系统对话框）和拖进窗口的文件都拿得到本机路径（Tauri 的 tauri://drag-drop 事件），
 *   上传源按路径向 Rust 读区段（file_read），整文件校验值由 Rust 算（file_hash，进度走 Channel）。
 * - 有路径的上传在关键时刻写记录（upload_journal_*，按账号分开）；登录后 restoreUploads 读回记录，
 *   文件还在、大小和修改时间没变就从服务端已收到的位置接着传。粘贴之类没有路径的上传不写记录。
 * - 记录暂存在应用数据目录（「本地加密库、登录态与本地搜索」未合并）：只有路径、大小、校验值和会话 ID，没有消息内容。
 */
import { plainName } from '@im/core'
import type { FileHasher, UploadRecord, UploadSource } from '@im/core'
import { im } from '../client'
import { toast } from '../im/notify'
import { desktopHooks, enqueueUpload, transferPanelOpen, uploads } from '../im/transfers'
import { Channel, invoke } from './bridge'

/** Rust file_stat 的结果：修改时间是毫秒。 */
export interface PathStat {
  name: string
  size: number
  modified: number
  /** 是文件夹（拖进来的可能是文件夹）。 */
  dir: boolean
}

/** 图片按路径读进来取宽高、发出后直接显示；太大的图片按文件发（不读进内存）。 */
const MAX_IMAGE_READ = 30 * 1024 * 1024

export function statPath(path: string): Promise<PathStat> {
  return invoke<PathStat>('file_stat', { path })
}

/** 按本机路径的上传源：读区段交给 Rust。 */
export function pathSource(path: string, stat: PathStat): UploadSource {
  return {
    name: plainName(stat.name),
    size: stat.size,
    lastModified: stat.modified,
    path,
    slice: (start, end) => invoke<ArrayBuffer>('file_read', { path, start, end }),
  }
}

let hashSeq = 0

/** 整文件 SHA-256 由 Rust 流式计算；取消时通知 Rust 停下。 */
export const hashPath: FileHasher = async (source, opts = {}) => {
  if (!source.path) throw new Error('没有本机路径')
  const job = `h${Date.now().toString(36)}-${++hashSeq}`
  const progress = new Channel<number>((done) => opts.onProgress?.(done, source.size))
  const onAbort = () => void invoke('file_hash_cancel', { job }).catch(() => undefined)
  const aborted = () => new DOMException('已取消', 'AbortError')
  opts.signal?.addEventListener('abort', onAbort, { once: true })
  try {
    if (opts.signal?.aborted) throw aborted()
    const hex = await invoke<string>('file_hash', { path: source.path, job, onProgress: progress })
    if (opts.signal?.aborted) throw aborted()
    return hex
  } catch (e) {
    // 取消后 Rust 返回“已取消”：按取消处理，上传引擎不会把它当成失败
    throw opts.signal?.aborted ? aborted() : e
  } finally {
    opts.signal?.removeEventListener('abort', onAbort)
    progress.close()
  }
}

/** 当前登录的账号：服务器 + 用户 ID；记录按它分开，换账号登录不会接着传别人的文件。 */
let account = ''

export function accountKey(userId: number): string {
  const server = new URL(im.rest.resolveUrl('/'), location.href).host
  return `${server}#${userId}`
}

function save(rec: UploadRecord): void | Promise<void> {
  if (!account || !rec.path) return // 没有路径的上传重启后打不开，不写
  return invoke<void>('upload_journal_save', { account, record: rec }).catch(() => undefined)
}

function remove(taskId: string): void | Promise<void> {
  if (!account) return
  return invoke<void>('upload_journal_remove', { account, taskId }).catch(() => undefined)
}

/** 桌面端启动时调用一次：接上按路径计算校验值和上传记录。 */
export function installFileHooks(): void {
  desktopHooks.hashPath = hashPath
  desktopHooks.journal = { save, remove }
}

/**
 * 登录后调用：读回上次没传完的记录，文件没变就接着传。
 * 文件找不到、大小或修改时间变了：丢掉记录、取消服务端的上传会话，提示一次。返回恢复的个数。
 */
export async function restoreUploads(userId: number): Promise<number> {
  account = accountKey(userId)
  let records: UploadRecord[]
  try {
    records = await invoke<UploadRecord[]>('upload_journal_list', { account })
  } catch {
    return 0
  }
  let restored = 0
  const dropped: string[] = []
  for (const rec of records) {
    if (uploads.get(rec.taskId)) continue
    const stat = rec.path ? await statPath(rec.path).catch(() => undefined) : undefined
    const same = stat && stat.size === rec.size && (rec.lastModified === undefined || stat.modified === rec.lastModified)
    if (!rec.path || !stat || !same) {
      dropped.push(rec.name)
      void remove(rec.taskId)
      if (rec.uploadId) void im.files.cancelUpload(rec.uploadId).catch(() => undefined)
      continue
    }
    uploads.restore(rec, pathSource(rec.path, stat))
    restored++
  }
  if (restored) transferPanelOpen.value = true
  if (dropped.length === 1) toast(`${dropped[0]} 已改动或找不到，没有继续上传`, 'warn', 5000)
  else if (dropped.length > 1) toast(`${dropped.length} 个文件已改动或找不到，没有继续上传`, 'warn', 5000)
  return restored
}

/** 退出登录：后面的记录不再写到上一个账号下。 */
export function forgetAccount(): void {
  account = ''
}

/** 按本机路径把文件发到会话（选文件对话框、拖进窗口）。返回发出和加入队列的个数。 */
export async function sendPaths(convId: number, paths: string[]): Promise<number> {
  let added = 0
  let queued = false
  let folders = 0
  for (const path of paths) {
    const stat = await statPath(path).catch(() => undefined)
    if (stat?.dir) {
      folders++
      continue
    }
    if (!stat) {
      toast(paths.length > 1 ? `${path}：读不到这个文件` : '读不到这个文件', 'warn', 4000)
      continue
    }
    const source = pathSource(path, stat)
    const readImage = async () =>
      stat.size <= MAX_IMAGE_READ ? new Blob([await source.slice(0, stat.size)]) : undefined
    const r = await enqueueUpload(convId, source, readImage, paths.length > 1)
    if (r) added++
    if (r === 'queued') queued = true
  }
  if (folders) toast('不能直接发送文件夹，请先压缩成一个文件再发送', 'warn', 4000)
  if (queued) transferPanelOpen.value = true
  return added
}

/** 系统的“选择文件”对话框（可多选）；取消时为空数组。 */
export function pickFiles(): Promise<string[]> {
  return invoke<string[]>('pick_files')
}
