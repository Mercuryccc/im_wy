/**
 * 文件传输：上传引擎（@im/core 的 UploadManager）的单例、传输列表的响应式镜像、发文件和图片消息、下载。
 *
 * - 发送：预检（大小、类型、文件名）→ 图片读出宽高（读不出就按文件发）→ 加入上传队列；
 *   上传完成后经发送队列发 image / file 消息（断线时排队，和文字消息一样）；
 * - 浏览器端上传状态只在内存里：刷新页面后要重新选同一个文件，服务端按相同参数取回原会话，只传缺的块；
 * - 断网：上传停在“网络中断，已暂停在 x%”，连接恢复（im 重新上线或浏览器 online 事件）后自动继续；
 * - 下载：浏览器端申请一次性票据，交给浏览器原生下载（大文件不读进内存）；桌面端用 @im/core 的 DownloadManager
 *   分段取、写进临时文件，断开后接着下；
 * - 桌面端的接入点（「截图、标注与桌面端文件集成」）：desktopHooks.pickSave 选择保存位置，desktopHooks.downloads 下载，
 *   desktopHooks.journal 记下未完成的上传，重启后用 uploads.restore 继续；截图结果用 sendFiles 按图片发送。
 */
import { computed, ref, shallowRef } from 'vue'
import {
  ApiError,
  DownloadMismatch,
  UploadManager,
  blobSource,
  defaultFileHasher,
  interruptReason,
  isImageFile,
  plainName,
  uploadView,
  type DownloadManager,
  type DownloadSnapshot,
  type FileHasher,
  type UploadJournal,
  type UploadManagerOptions,
  type UploadRecord,
  type UploadSnapshot,
  type UploadSource,
} from '@im/core'
import type { FileInfo } from '@im/protocol'
import { im } from '../client'
import { DesktopError } from '../desktop/bridge'
import { rememberLocalImage } from './images'
import { toast } from './notify'

/** 聊天文件上传任务带的信息：发到哪个会话、按什么消息发。 */
export interface ChatUploadMeta {
  convId: number
  kind: 'image' | 'file'
  width?: number
  height?: number
}

export interface DownloadRecord {
  key: string
  fileId: number
  name: string
  size: number
  at: number
  /** 桌面端：下载的进度和结果（浏览器端不设，浏览器自己管下载）。 */
  job?: DownloadSnapshot
}

export interface DesktopHooks {
  /** 桌面端：选择保存位置；用户取消时返回 undefined。浏览器端不设，用票据交给浏览器下载。 */
  pickSave?: (name: string) => Promise<string | undefined>
  /** 桌面端：下载引擎，每次变化用 downloadChanged 报过来。 */
  downloads?: DownloadManager
  /** 桌面端：未完成的上传写进本地库，重启后继续。 */
  journal?: UploadJournal
  /** 桌面端：有本机路径的文件由 Rust 计算校验值（不经过 WebView 读整个文件）。 */
  hashPath?: FileHasher
  /** 桌面端：登录后（读回上次没传完的上传）、退出登录后。 */
  loggedIn?: (userId: number) => void
  loggedOut?: () => void
}

/** 桌面端在启动时填上（见文件头）。 */
export const desktopHooks: DesktopHooks = {}

const journal: UploadJournal = {
  save: (rec: UploadRecord) => desktopHooks.journal?.save(rec),
  remove: (taskId: string) => desktopHooks.journal?.remove(taskId),
}

const browserHasher = defaultFileHasher()
const hasher: FileHasher = (source, opts) =>
  source.path && desktopHooks.hashPath ? desktopHooks.hashPath(source, opts) : browserHasher(source, opts)

/** 文件策略存在本账号的本地库里（session 接上）；浏览器端只在内存里。 */
export const policyStore: Partial<NonNullable<UploadManagerOptions['policyStore']>> = {}

/** 上传引擎：同时最多 2 个任务，其余排队。 */
export const uploads = new UploadManager({
  api: im.files,
  journal,
  hasher,
  offline: () => im.state === 'degraded',
  policyStore: { load: async () => policyStore.load?.(), save: async (p) => policyStore.save?.(p) },
})

/** 发消息（session 里接上同步引擎的发送队列）；在这里留一个口子，免得和 session 互相引用。 */
export const messageSender: { send?: (convId: number, kind: string, content: unknown) => Promise<string> } = {}

export interface DirectFileInput {
  source: UploadSource
  sha256: string
  width?: number
  height?: number
}

/** 降级时直连发文件（direct.ts 接上）：active 为 true 时不排队上传，直接发给对方。 */
export const directSender: { active?: () => boolean; send?: (convId: number, f: DirectFileInput) => Promise<boolean> } = {}

const uploadList = shallowRef<UploadSnapshot[]>([])
const downloadList = shallowRef<DownloadRecord[]>([])
/** 传输列表（聊天区右侧）是否展开。 */
export const transferPanelOpen = ref(false)
/** 传输列表展开时看不看得到（MainShell 填）：它在聊天区右侧，别的页面、没打开会话、预览或大图盖着时看不到。 */
export const transferPanelReachable = ref(false)
/** 正在看大图（ImageViewer 填）：盖住整个窗口。 */
export const imageViewerOpen = ref(false)
/** 本次打开页面后下载过的文件 ID（卡片显示“已开始下载”）。 */
const downloaded = ref(new Set<number>())
/** 桌面端：本次运行中下载到本机的文件 ID → 保存路径（卡片显示“已下载到本机 · 打开所在文件夹”）。 */
const savedPaths = shallowRef(new Map<number, string>())
/** 本人存进过文件库的文件 ID → 最近一次存到的空间：服务端没有查询的接口，只在本次运行期间有（spaces.md）。 */
const storedIn = shallowRef(new Map<number, string>())
/** 秒传发出的消息 ID（本人的文件卡片显示“秒传完成”）。 */
const instantMsgs = ref(new Set<string>())

/** 全部上传任务（不含已取消的），按加入顺序。 */
export const uploadSnapshots = computed(() => uploadList.value)
export const downloadRecords = computed(() => downloadList.value)
/** 某个会话里还没变成消息的上传（消息流末尾的上传卡片）。 */
export function uploadsOf(convId: number): UploadSnapshot[] {
  return uploadList.value.filter((s) => s.phase !== 'done' && (s.meta as ChatUploadMeta | undefined)?.convId === convId)
}
export const hasTransfers = computed(() => uploadList.value.length > 0 || downloadList.value.length > 0)
export const activeTransferCount = computed(() => uploadList.value.filter((s) => uploadView(s).group === 'active').length)

export function markStored(fileId: number, space: string): void {
  storedIn.value = new Map(storedIn.value).set(fileId, space)
}

export function storedInOf(fileId: number): string | undefined {
  return storedIn.value.get(fileId)
}

export function isDownloaded(fileId: number): boolean {
  return downloaded.value.has(fileId)
}

/** 桌面端：下载停在“中断”，还没下完。 */
export function isInterrupted(fileId: number): boolean {
  return downloadList.value.some((d) => d.fileId === fileId && d.job?.phase === 'interrupted')
}

/** 桌面端下载到本机的位置；没下载过或下载失败时为 undefined。 */
export function savedPathOf(fileId: number): string | undefined {
  return savedPaths.value.get(fileId)
}

export function wasInstant(msgId: string): boolean {
  return instantMsgs.value.has(msgId)
}

const delivered = new Set<string>()
/** 图片任务的本机文件：上传完成后拿它直接显示，不等缩略图。 */
const localImages = new Map<string, Blob>()
const MAX_FINISHED = 100
/** 传完了、后面的事还没做好的（文件库还没登记，files/uploads.ts 接上）：不能从列表里去掉。 */
export const unfinished: { test?: (s: UploadSnapshot) => boolean } = {}

uploads.onChange((s) => {
  const list = uploadList.value
  const i = list.findIndex((x) => x.id === s.id)
  let next: UploadSnapshot[]
  if (s.phase === 'canceled') {
    next = i >= 0 ? list.filter((x) => x.id !== s.id) : list
    localImages.delete(s.id)
  } else if (i >= 0) {
    next = list.slice()
    next[i] = s
  } else {
    next = [...list, s]
  }
  // 已完成的只留最近 100 个
  const done = next.filter((x) => x.phase === 'done' && !unfinished.test?.(x))
  if (done.length > MAX_FINISHED) {
    const drop = new Set(done.slice(0, done.length - MAX_FINISHED).map((x) => x.id))
    next = next.filter((x) => !drop.has(x.id))
  }
  uploadList.value = next
  if (s.phase === 'done' && s.file && !delivered.has(s.id)) {
    delivered.add(s.id)
    void deliver(s, s.file)
  }
})

async function deliver(s: UploadSnapshot, file: FileInfo): Promise<void> {
  const meta = s.meta as ChatUploadMeta | undefined
  const local = localImages.get(s.id)
  localImages.delete(s.id)
  if (!meta?.convId || !messageSender.send) return
  if (local && meta.kind === 'image') rememberLocalImage(file.id, local)
  // 服务端按文件记录补全名称、大小和类型（messages.md「文件引用」），这里带上只为发出前先显示
  const ref = { id: file.id, name: file.name, size: file.size, mime: file.mime }
  const content = meta.kind === 'image' ? { file: ref, width: meta.width ?? 0, height: meta.height ?? 0 } : { file: ref }
  const msgId = await messageSender.send(meta.convId, meta.kind, content)
  if (s.instant) instantMsgs.value = new Set(instantMsgs.value).add(msgId)
}

/** 读出图片的宽高；读不出（不是图片、文件坏了）为 undefined，按文件发送。 */
export function imageSize(file: Blob): Promise<{ width: number; height: number } | undefined> {
  return new Promise((resolve) => {
    const url = URL.createObjectURL(file)
    const img = new Image()
    const done = (v: { width: number; height: number } | undefined) => {
      clearTimeout(timer)
      URL.revokeObjectURL(url)
      resolve(v)
    }
    const timer = setTimeout(() => done(undefined), 10_000)
    img.onload = () => done(img.naturalWidth && img.naturalHeight ? { width: img.naturalWidth, height: img.naturalHeight } : undefined)
    img.onerror = () => done(undefined)
    img.src = url
  })
}

/** 粘贴的截图没有像样的文件名时起一个：“截图 2026-12-21 09.41.05.png”。 */
export function pastedName(file: File, now = new Date()): string {
  if (file.name && file.name !== 'image.png') return file.name
  const pad = (n: number) => String(n).padStart(2, '0')
  const ext = /^image\/(png|jpeg|gif|webp|bmp)$/.exec(file.type)?.[1]?.replace('jpeg', 'jpg') ?? 'png'
  return `截图 ${now.getFullYear()}-${pad(now.getMonth() + 1)}-${pad(now.getDate())} ${pad(now.getHours())}.${pad(now.getMinutes())}.${pad(now.getSeconds())}.${ext}`
}

/**
 * 把文件发到会话：逐个预检，不合规的提示原因后跳过，其余加入上传队列并展开传输列表。
 * 返回发出和加入队列的个数。names 可以给粘贴的截图换个名字。
 */
export async function sendFiles(convId: number, files: File[], names?: string[]): Promise<number> {
  let added = 0
  let queued = false
  for (const [i, file] of files.entries()) {
    const source = blobSource(file, names?.[i] ?? file.name)
    const r = await enqueueUpload(convId, source, () => Promise.resolve(file), files.length > 1)
    if (r) added++
    if (r === 'queued') queued = true
  }
  if (queued) transferPanelOpen.value = true
  return added
}

/**
 * 预检一个文件并加入上传队列（浏览器端的 File 和桌面端按路径打开的文件共用）。
 * readImage 只在文件名像图片时调用，读出内容用来取宽高、上传完成后直接显示。
 * 返回 sent 已直连发给对方、queued 加入了队列，不能发的返回 false。
 */
export async function enqueueUpload(convId: number, source: UploadSource, readImage: () => Promise<Blob | undefined>, many = false): Promise<'sent' | 'queued' | false> {
  const problem = await uploads.check({ name: source.name, size: source.size })
  if (problem) {
    toast(many ? `${source.name}：${problem}` : problem, 'warn', 4000)
    return false
  }
  const meta: ChatUploadMeta = { convId, kind: 'file' }
  let image: Blob | undefined
  if (isImageFile(source.name, source.type)) {
    image = await readImage().catch(() => undefined)
    const dim = image ? await imageSize(image) : undefined
    if (dim) Object.assign(meta, { kind: 'image', ...dim })
  }
  if (directSender.active?.() && directSender.send) {
    if (source.size > 200 * 1024 * 1024) toast('正在准备文件，稍等一下再发出')
    const sha256 = await hasher(source, {}).catch(() => undefined)
    if (sha256 && (await directSender.send(convId, { source, sha256, width: meta.width, height: meta.height }))) return 'sent'
  }
  const task = uploads.add(source, { purpose: 'chat', conv_id: convId }, { ...meta })
  if (meta.kind === 'image' && image) localImages.set(task.id, image)
  return 'queued'
}

export function pauseUpload(id: string): void {
  uploads.get(id)?.pause()
}

export function resumeUpload(id: string): void {
  uploads.get(id)?.resume()
}

export function cancelUpload(id: string): void {
  const task = uploads.get(id)
  if (task) task.cancel()
  else uploadList.value = uploadList.value.filter((s) => s.id !== id)
}

/** 网络恢复：中断的上传接着传，桌面端中断的下载接着下。 */
export function networkRestored(): void {
  uploads.networkRestored()
  desktopHooks.downloads?.networkRestored()
}

/** 文件不能下载、不能看时的说明。 */
export function fileErrorText(e: unknown, fallback = '下载失败，请重试'): string {
  if (e instanceof ApiError) {
    if (e.code === 'file_gone') return '文件已撤回或已过保留期'
    if (e.code === 'not_found') return '文件不存在或没有权限'
    if (e.code === 'rate_limited') return '操作太频繁，请稍后再试'
    return e.message || fallback
  }
  if (e instanceof DownloadMismatch || e instanceof DesktopError) return e.message
  return e instanceof TypeError ? '网络连接失败，请稍后重试' : fallback
}

let downloadSeq = 0

/** 桌面端：选好的位置正有别的文件在下载时提示换一个，返回 true。直连收文件也要先问。 */
export function savePathTaken(path: string): boolean {
  if (!desktopHooks.downloads?.holder(path)) return false
  toast('这个位置正有文件在下载，请换一个文件名', 'warn', 4000)
  return true
}

/** 桌面端：下载的进度、“继续”“取消”都在传输列表里，开始后展开它；现在看不到的说一声在哪里。 */
function showDownload(text: string): void {
  transferPanelOpen.value = true
  if (!transferPanelReachable.value) toast(`${text}，进度在会话右侧的传输列表里`)
}

/** 下载文件：桌面端选择保存位置；浏览器端申请一次性票据后交给浏览器下载。 */
export async function downloadFile(file: { id: number; name: string; size: number }): Promise<boolean> {
  if (file.id <= 0) {
    toast('文件还没有上传，不能下载', 'warn')
    return false
  }
  file = { ...file, name: plainName(file.name) }
  try {
    const { downloads, pickSave } = desktopHooks
    if (downloads && pickSave) {
      const path = await pickSave(file.name)
      if (!path) return false
      // 同一个文件又选了同一个位置：中断的接着下，不用换名；再中断时重新提示
      const same = downloads.holder(path)
      if (same?.fileId === file.id && same.phase !== 'canceled') {
        toldInterrupt.delete(same.id)
        downloads.retarget(same.id)
        downloads.resume(same.id)
        showDownload('这个文件正在下载')
        return true
      }
      if (savePathTaken(path)) return false
      downloads.add(file, path)
      showDownload('已开始下载')
      return true
    }
    const ticket = await im.files.downloadTicket(file.id)
    saveUrl(im.rest.resolveUrl(ticket.url), file.name)
  } catch (e) {
    toast(fileErrorText(e), 'bad', 4000)
    return false
  }
  putDownload({ key: `d${++downloadSeq}`, fileId: file.id, name: file.name, size: file.size, at: Date.now() })
  return true
}

/** 加入或更新一条下载记录；已结束的只留最近 100 个。 */
function putDownload(rec: DownloadRecord): void {
  const old = downloadList.value.some((d) => d.key === rec.key)
  const list = old ? downloadList.value.map((d) => (d.key === rec.key ? rec : d)) : [rec, ...downloadList.value]
  let ended = 0
  downloadList.value = list.filter((d) => (d.job && !d.job.finishedAt) || ++ended <= MAX_FINISHED)
  downloaded.value = new Set(downloaded.value).add(rec.fileId)
}

/** 提示过中断的下载，当时的原因和下到哪里：都没变的不再弹。 */
const toldInterrupt = new Map<string, string>()

/** 桌面端：下载有变化。下完记下保存位置，换过名字的说一声，列表里写实际的文件名；中断、失败时提示原因，失败的卡片回到“未下载”，可以在传输列表里重试。 */
export function downloadChanged(s: DownloadSnapshot): void {
  if (s.phase === 'interrupted') {
    const reason = interruptReason(s)
    const now = `${reason} ${s.received}`
    if (toldInterrupt.get(s.id) !== now) {
      toast(`${s.name}：${reason}，${reason === '网络中断' ? '恢复后自动继续' : '下载已暂停，可以在传输列表里继续'}`, 'warn', 4000)
    }
    toldInterrupt.set(s.id, now)
  }
  const name = s.phase === 'done' ? s.path.split('\\').pop() || s.name : s.name
  const chosen = downloadList.value.find((d) => d.key === s.id)?.job?.path
  if (s.phase === 'done' && chosen && chosen !== s.path) toast(`原来的位置已有别的文件，已存成“${name}”`, 'warn', 4000)
  if (s.phase !== 'canceled') putDownload({ key: s.id, fileId: s.fileId, name, size: s.size, at: s.finishedAt ?? s.createdAt, job: s })
  else downloadList.value = downloadList.value.filter((d) => d.key !== s.id)
  if (s.phase === 'done') savedPaths.value = new Map(savedPaths.value).set(s.fileId, s.path)
  if (s.phase !== 'failed' && s.phase !== 'canceled') return
  const left = new Set(downloaded.value)
  left.delete(s.fileId)
  downloaded.value = left
  if (s.phase === 'failed') toast(`${s.name}：${fileErrorText(s.error)}`, 'bad', 4000)
}

export function resumeDownload(key: string): void {
  desktopHooks.downloads?.resume(key)
}

export function cancelDownload(key: string): void {
  desktopHooks.downloads?.cancel(key)
}

/** 交给浏览器下载：带票据的地址不需要令牌，响应头是 attachment，不会离开当前页面。 */
export function saveUrl(url: string, name: string): void {
  const a = document.createElement('a')
  a.href = url
  a.download = plainName(name)
  a.rel = 'noopener'
  a.style.display = 'none'
  document.body.appendChild(a)
  a.click()
  a.remove()
}

/** 退出登录：取消全部上传（服务端删除未完成的会话）和下载（删掉临时文件），清空传输列表。 */
export function resetTransfers(): void {
  desktopHooks.downloads?.reset()
  for (const s of uploads.list()) uploads.get(s.id)?.cancel()
  for (const s of uploads.list()) uploads.remove(s.id)
  uploadList.value = []
  downloadList.value = []
  downloaded.value = new Set()
  savedPaths.value = new Map()
  storedIn.value = new Map()
  instantMsgs.value = new Set()
  delivered.clear()
  localImages.clear()
  toldInterrupt.clear()
  transferPanelOpen.value = false
}
