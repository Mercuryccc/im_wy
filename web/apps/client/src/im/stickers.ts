/**
 * 收藏表情（docs/api/http/stickers.md）：表情面板里的“收藏”页、表情消息、“添加到表情”。
 *
 * - 列表在第一次打开表情面板时取；收到 stickers_changed（含本终端发起的修改）后重新取；
 *   断线重连后记为过期，下次打开面板再取（离线期间可能错过了推送，stickers.md「stickers_changed」）；
 * - 从本机图片添加：先按 files.md 以 sticker 用途上传（单独的上传引擎，不进传输列表），再调添加接口；
 *   从收到的图片、表情添加：直接用消息里的文件 ID；内容相同的已在列表里时服务端返回已有的那个；
 * - 删除、移到最前、拖动排序：先改本地列表，失败时提示并取回服务端的列表；
 * - 发表情：经发送队列发 sticker 消息，不带引用回复（messages.md「sticker」）。
 * 浏览器端只放在内存里，不写本地存储。
 */
import { ref, shallowRef } from 'vue'
import { ApiError, UploadManager, blobSource, stickerProblem, stickerSizeError, type UploadSnapshot } from '@im/core'
import { StickerMaxCount, type FileInfo, type Sticker, type StickerContent } from '@im/protocol'
import { im } from '../client'
import { toast } from './notify'
import { fileErrorText, messageSender } from './transfers'

/** 本人的收藏表情，按本人排好的顺序（新添加的在最前）。 */
export const stickers = shallowRef<Sticker[]>([])
/** 取到过列表（面板据此区分“加载中”和“还没有收藏”）。 */
export const stickersLoaded = ref(false)
/** 第一次取列表失败（已有列表时重新取失败不打扰，仍显示旧的）。 */
export const stickersFailed = ref(false)
/** 正在从本机图片添加的个数（面板上的“添加”按钮显示进行中）。 */
export const stickersAdding = ref(0)

let stale = true
let loadSeq = 0
let loading = false

/** 表情图片很小（不超过 1 MB），单独一个上传引擎：不进传输列表，不做断点续传记录。 */
const uploader = new UploadManager({ api: im.files, maxActive: 1 })

/** 打开表情面板时调用：没取过或过期了才取。 */
export function ensureStickers(): void {
  if (stale && !loading) void loadStickers()
}

export async function loadStickers(): Promise<void> {
  const seq = ++loadSeq
  stale = false
  loading = true
  try {
    const res = await im.files.stickers()
    if (seq !== loadSeq) return
    stickers.value = res.items ?? []
    stickersLoaded.value = true
    stickersFailed.value = false
  } catch {
    if (seq !== loadSeq) return
    stale = true
    if (!stickersLoaded.value) stickersFailed.value = true
  } finally {
    if (seq === loadSeq) loading = false
  }
}

/** stickers_changed：取过列表的马上重新取；没打开过面板的等打开时再取。 */
export function stickersChanged(): void {
  if (stickersLoaded.value || loading) void loadStickers()
  else stale = true
}

/** 断线重连：期间可能错过了推送，下次打开面板时重新取。 */
export function markStickersStale(): void {
  stale = true
}

/** 退出登录：清空列表，取消还没传完的表情图片。 */
export function resetStickers(): void {
  loadSeq++
  loading = false
  stale = true
  for (const s of uploader.list()) {
    uploader.get(s.id)?.cancel()
    uploader.remove(s.id)
  }
  stickers.value = []
  stickersLoaded.value = false
  stickersFailed.value = false
  stickersAdding.value = 0
}

/** 添加表情失败时给用户看的原因。 */
export function stickerErrorText(e: unknown): string {
  if (e instanceof ApiError) {
    switch (e.code) {
      case 'sticker_full': {
        const max = typeof e.details.max_count === 'number' ? e.details.max_count : StickerMaxCount
        return `收藏的表情已满 ${max} 个，先删掉一些再添加`
      }
      case 'file_too_large':
        return stickerProblem('a.png', Number.MAX_SAFE_INTEGER) ?? '图片太大'
      case 'invalid_request':
      case 'file_type_not_allowed':
        return stickerSizeError(e.details) ?? stickerProblem('a.bmp', 1) ?? '图片格式不对'
      case 'not_found':
        return '图片不存在或没有权限，可能已经撤回'
      default:
        return fileErrorText(e, '没有添加到表情，请重试')
    }
  }
  if (e instanceof UploadFailed) return e.message
  return fileErrorText(e, '没有添加到表情，请重试')
}

class UploadFailed extends Error {}

function isFull(): boolean {
  return stickersLoaded.value && stickers.value.length >= StickerMaxCount
}

/** 用文件 ID 加进收藏；已在收藏里的（服务端返回已有的那个）只提示，不改顺序。 */
async function addById(fileId: number): Promise<void> {
  const known = stickersLoaded.value ? new Set(stickers.value.map((s) => s.id)) : undefined
  const added = await im.files.addSticker(fileId)
  if (known?.has(added.id)) {
    toast('这个表情已经在收藏里了', 'info')
    return
  }
  // 新加入的排在最前；随后的 stickers_changed 再以服务端为准
  if (stickersLoaded.value) stickers.value = [added, ...stickers.value.filter((s) => s.id !== added.id)]
  toast('已添加，在表情面板的“收藏”里', 'ok')
}

/** 收到的图片或表情消息“添加到表情”。 */
export async function addStickerFromMessage(fileId: number): Promise<boolean> {
  if (!fileId) {
    toast('图片还没有上传，不能添加', 'warn')
    return false
  }
  // 没打开过表情面板时先取一次列表：才分得清是新加的还是已经收藏过的，也能先判断满没满
  if (!stickersLoaded.value) await loadStickers()
  if (isFull()) {
    toast(stickerErrorText(new ApiError(409, 'sticker_full', '')), 'warn', 4000)
    return false
  }
  try {
    await addById(fileId)
    return true
  } catch (e) {
    toast(stickerErrorText(e), 'bad', 4000)
    return false
  }
}

/** 从本机图片添加：本机先检查格式和大小，上传后加进收藏。 */
export async function addStickerFromFile(file: File): Promise<boolean> {
  const problem = stickerProblem(file.name, file.size, file.type)
  if (problem) {
    toast(problem, 'warn', 4000)
    return false
  }
  if (!stickersLoaded.value) await loadStickers()
  if (isFull()) {
    toast(stickerErrorText(new ApiError(409, 'sticker_full', '')), 'warn', 4000)
    return false
  }
  stickersAdding.value++
  try {
    const info = await uploadSticker(file)
    await addById(info.id)
    return true
  } catch (e) {
    toast(stickerErrorText(e), 'bad', 4000)
    return false
  } finally {
    stickersAdding.value = Math.max(0, stickersAdding.value - 1)
  }
}

/** 按 files.md 上传，用途 sticker；断网、失败都算这次没加成（取消服务端的上传会话），由用户再试。 */
function uploadSticker(file: File): Promise<FileInfo> {
  return new Promise((resolve, reject) => {
    // 先挂上监听再加任务，任务号要等 add 返回后才知道；放进对象里，监听里读到的总是最新值
    const task: { id?: string } = {}
    const finish = (s: UploadSnapshot, err?: Error): void => {
      off()
      uploader.remove(s.id)
      if (err) reject(err)
      else resolve(s.file!)
    }
    const off = uploader.onChange((s) => {
      if (s.id !== task.id) return
      if (s.phase === 'done' && s.file) finish(s)
      else if (s.phase === 'failed' || s.phase === 'interrupted') {
        const err = s.errorCode ? new ApiError(0, s.errorCode, s.error ?? '') : new UploadFailed(s.error || '图片没有上传成功，请重试')
        uploader.get(s.id)?.cancel()
        finish(s, err)
      } else if (s.phase === 'canceled') finish(s, new UploadFailed('已取消'))
    })
    task.id = uploader.add(blobSource(file, file.name || 'sticker.png'), { purpose: 'sticker' }).id
  })
}

export async function deleteSticker(id: number): Promise<void> {
  const before = stickers.value
  stickers.value = before.filter((s) => s.id !== id)
  try {
    await im.files.deleteSticker(id)
  } catch (e) {
    toast(e instanceof ApiError && e.code === 'not_found' ? '这个表情已经删掉了' : '没有删除，请重试', 'bad')
    void loadStickers()
  }
}

/** 把一个表情挪到 toIndex（拖动排序、“移到最前”）。 */
export async function moveSticker(id: number, toIndex: number): Promise<void> {
  const list = stickers.value.slice()
  const from = list.findIndex((s) => s.id === id)
  const to = Math.max(0, Math.min(list.length - 1, toIndex))
  if (from < 0 || from === to) return
  const [item] = list.splice(from, 1)
  list.splice(to, 0, item!)
  stickers.value = list
  try {
    await im.files.orderStickers(list.map((s) => s.id))
  } catch {
    // 多半是另一终端同时改了列表（ids 对不上）：取回服务端的顺序
    toast('顺序没有保存，已恢复为最新的列表', 'bad')
    void loadStickers()
  }
}

/** 发表情消息：服务端为本会话新建文件记录，入库后的文件 ID 以发送结果为准。 */
export async function sendSticker(convId: number, sticker: Sticker): Promise<void> {
  if (!messageSender.send) return
  if (im.state === 'degraded') {
    toast('降级期间不能发表情，恢复连接后再发', 'warn')
    return
  }
  const { id, name, size, mime } = sticker.file
  const content: StickerContent = { file: { id, name, size, mime }, width: sticker.width, height: sticker.height }
  await messageSender.send(convId, 'sticker', content)
}
