/**
 * 图片的取回与缓存：缩略图（消息流）和原图（看大图、表情）。
 *
 * - `<img>` 不能带 Authorization，所以用 fetch 带令牌取回后转成 blob 地址（files.md「缩略图」）；
 * - 缩略图还在生成（409 preview_not_ready）时先显示占位，隔一会儿再取，最多取 10 次；
 * - 本人刚发的图片直接用本机文件显示，不等服务端生成缩略图；
 * - 同时最多 4 个请求；缓存有上限，超出时丢掉最早的（释放 blob 地址），再显示时重新取。
 * 浏览器端只放在内存里，不写本地存储。
 */
import { reactive } from 'vue'
import { ApiError } from '@im/core'
import { im } from '../client'

export interface ImageSize {
  width: number
  height: number
}

/** 表情的边长上限（stickers.md）。 */
const STICKER_MAX_EDGE = 2048
/** 直连收到的图片：和服务端做缩略图的上限一样，约 6700 万像素。 */
const LOCAL_MAX_PIXELS = 64 << 20

export type ImageStatus = 'loading' | 'ready' | 'pending' | 'failed' | 'gone' | 'missing'

export interface ImageEntry {
  status: ImageStatus
  url?: string
  /** 本机文件生成的地址：缓存满了也不丢。 */
  local?: boolean
  /** 别人发来的原图：浏览器读出的宽高，读不出来为 undefined。 */
  size?: ImageSize
}

/** 直连收发、服务器上还没有的图片：给本机路径编一个负数 ID，和服务端的文件 ID 一起用。 */
const localPaths: string[] = []
export function localImageId(path: string): number {
  const i = localPaths.indexOf(path)
  return i >= 0 ? -1 - i : -localPaths.push(path)
}

/** 按路径读本机图片（桌面端接上）。 */
export const localImages: { read?: (path: string) => Promise<Blob> } = {}

function readLocal(id: number): Promise<Blob> {
  return localImages.read?.(localPaths[-1 - id]!) ?? Promise.reject(new Error('读不了本机图片'))
}

type Kind = 'thumb' | 'original'

const MAX_ENTRIES: Record<Kind, number> = { thumb: 300, original: 60 }
const MAX_TRIES = 10
const RETRY_MS = 2000
const PARALLEL = 4

const caches: Record<Kind, Map<number, ImageEntry>> = {
  thumb: reactive(new Map()) as Map<number, ImageEntry>,
  original: reactive(new Map()) as Map<number, ImageEntry>,
}
const tries = new Map<string, number>()
const timers = new Map<string, ReturnType<typeof setTimeout>>()
const queue: Array<() => Promise<void>> = []
let running = 0
let generation = 0

/** 取图（测试里替换）：缩略图或原图的字节。 */
export const imageFetchers = {
  thumb: (fileId: number): Promise<Blob> => im.files.thumbnail(fileId),
  original: (fileId: number): Promise<Blob> => im.files.previewContent(fileId),
  measure,
}

/**
 * 量宽高：放进页面才会解码，画布很大的图片文件可以很小，所以先用不放进页面的 Image 量。
 * 不自己读文件头：各种格式的边角情况和浏览器对不齐。
 */
function measure(url: string): Promise<ImageSize | undefined> {
  return new Promise((resolve) => {
    const img = new Image()
    img.onload = () => resolve(img.naturalWidth && img.naturalHeight ? { width: img.naturalWidth, height: img.naturalHeight } : undefined)
    img.onerror = () => resolve(undefined)
    img.src = url
  })
}

/** 认得的格式开头几个字节：PNG、JPEG、GIF、WebP、BMP。别的（例如 AVIF）浏览器量出的不一定是画面的大小。 */
const PNG = [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]
const JPEG = [0xff, 0xd8, 0xff]
const TEXT_MAGIC = /^(GIF8[79]a|RIFF[^]{4}WEBP|BM)/
/** 只比前 5 个字节：浏览器不看第 6 个。 */
const EXIF = [0x45, 0x78, 0x69, 0x66, 0]
/** 写着后面还有别的图（例如 HDR 增益图）在文件里什么位置，在 APP2 段的开头：前面是 ff e2 和两个字节的长度。 */
const MPF = [0x4d, 0x50, 0x46, 0]
const APP2 = [0xff, 0xe2]
const matchAt = (bytes: Uint8Array, want: number[], at = 0): boolean => want.every((b, k) => bytes[at + k] === b)

/** 把标记的第一个字节改成 0，浏览器就不认了；长度不变。 */
function blank(bytes: Uint8Array, mark: number[], segment: number[] = []): void {
  for (let i = bytes.indexOf(mark[0]!); i >= 0; i = bytes.indexOf(mark[0]!, i + 1)) if (matchAt(bytes, mark, i) && matchAt(bytes, segment, i - 4)) bytes[i] = 0
}

/**
 * 别人发来的原图：显示用的地址和宽高。不认识的格式算读不出宽高。JPEG 换成处理过的副本，下载、转发的仍是原文件：
 * - 显示的不带附加的图：浏览器会按它自己的大小一起解出来，量到的只是主图；
 * - 量的再去掉 EXIF：写了分辨率时浏览器给的是换算过的宽高。显示的要留着，靠它转正。
 */
async function prepare(blob: Blob): Promise<{ url: string; size?: ImageSize }> {
  const measured = (url: string): Promise<ImageSize | undefined> => imageFetchers.measure(url).catch(() => undefined)
  const head = new Uint8Array(await blob.slice(0, 12).arrayBuffer())
  if (!matchAt(head, JPEG)) {
    const url = URL.createObjectURL(blob)
    return { url, size: matchAt(head, PNG) || TEXT_MAGIC.test(String.fromCharCode(...head)) ? await measured(url) : undefined }
  }
  const bytes = new Uint8Array(await blob.arrayBuffer())
  blank(bytes, MPF, APP2) // 画面数据里碰巧一样的不能动
  const url = URL.createObjectURL(new Blob([bytes], { type: 'image/jpeg' }))
  blank(bytes, EXIF)
  const copy = URL.createObjectURL(new Blob([bytes], { type: 'image/jpeg' }))
  const size = await measured(copy)
  URL.revokeObjectURL(copy)
  return { url, size }
}

/** 缓存里的状态（响应式）；没取过为 undefined。 */
export function imageEntry(kind: Kind, fileId: number): ImageEntry | undefined {
  return caches[kind].get(fileId)
}

/** 取回的表情原图边长超过上限（或读不出宽高）：先不放进页面，点了才显示。不看消息里的宽高，那是发送的人填的。 */
export function stickerTooLarge(entry: ImageEntry): boolean {
  return !entry.local && (!entry.size || Math.max(entry.size.width, entry.size.height) > STICKER_MAX_EDGE)
}

/** 直连收到的图片用原文件当缩略图：太大的也不直接显示。 */
export function localTooLarge(fileId: number, entry: ImageEntry): boolean {
  return fileId < 0 && (!entry.size || entry.size.width * entry.size.height > LOCAL_MAX_PIXELS)
}

/** 开始取图；取过的（在取、取到、取不到）不重复取，force 用于“重试”。 */
export function loadImage(kind: Kind, fileId: number, force = false): void {
  if (!fileId) return
  const cache = caches[kind]
  const cur = cache.get(fileId)
  if (cur && !force) return
  if (cur && (cur.status === 'loading' || cur.status === 'ready')) return
  const key = `${kind}:${fileId}`
  if (force) tries.delete(key)
  clearTimeout(timers.get(key))
  timers.delete(key)
  cache.set(fileId, { status: cur?.status === 'pending' ? 'pending' : 'loading' })
  enqueue(() => fetchOne(kind, fileId, key))
}

/** 本人刚发的图片：直接用本机文件，缩略图和原图都是它。 */
export function rememberLocalImage(fileId: number, file: Blob): void {
  if (!fileId) return
  const url = URL.createObjectURL(file)
  for (const kind of ['thumb', 'original'] as const) {
    drop(kind, fileId)
    caches[kind].set(fileId, { status: 'ready', url, local: true })
  }
}

/** 退出登录：清空缓存，释放全部 blob 地址。 */
export function clearImages(): void {
  generation++
  for (const timer of timers.values()) clearTimeout(timer)
  timers.clear()
  tries.clear()
  queue.length = 0
  const urls = new Set<string>()
  for (const cache of Object.values(caches)) {
    for (const e of cache.values()) if (e.url) urls.add(e.url)
    cache.clear()
  }
  for (const url of urls) URL.revokeObjectURL(url)
}

function enqueue(job: () => Promise<void>): void {
  queue.push(job)
  pump()
}

function pump(): void {
  while (running < PARALLEL && queue.length) {
    const job = queue.shift()!
    running++
    void job().finally(() => {
      running--
      pump()
    })
  }
}

async function fetchOne(kind: Kind, fileId: number, key: string): Promise<void> {
  const gen = generation
  const cache = caches[kind]
  try {
    const blob = await (fileId < 0 ? readLocal(fileId) : imageFetchers[kind](fileId))
    if (gen !== generation) return
    const { url, size } = kind === 'original' || fileId < 0 ? await prepare(blob) : { url: URL.createObjectURL(blob), size: undefined }
    if (gen !== generation) return URL.revokeObjectURL(url)
    tries.delete(key)
    drop(kind, fileId)
    cache.set(fileId, { status: 'ready', url, size })
    trim(kind)
  } catch (e) {
    if (gen !== generation) return
    const code = e instanceof ApiError ? e.code : ''
    if (code === 'preview_not_ready') {
      const n = (tries.get(key) ?? 0) + 1
      tries.set(key, n)
      if (n >= MAX_TRIES) {
        cache.set(fileId, { status: 'failed' })
        return
      }
      cache.set(fileId, { status: 'pending' })
      timers.set(
        key,
        setTimeout(() => {
          timers.delete(key)
          if (gen === generation && cache.get(fileId)?.status === 'pending') enqueue(() => fetchOne(kind, fileId, key))
        }, RETRY_MS),
      )
      return
    }
    cache.set(fileId, { status: code === 'file_gone' ? 'gone' : code === 'not_found' ? 'missing' : 'failed' })
  }
}

/** 释放一项的 blob 地址（本机文件的地址缩略图和原图共用，两边都不用了才释放）。 */
function drop(kind: Kind, fileId: number): void {
  const e = caches[kind].get(fileId)
  if (!e?.url) return
  const other = caches[kind === 'thumb' ? 'original' : 'thumb'].get(fileId)
  if (other?.url !== e.url) URL.revokeObjectURL(e.url)
}

function trim(kind: Kind): void {
  const cache = caches[kind]
  if (cache.size <= MAX_ENTRIES[kind]) return
  for (const [id, e] of cache) {
    if (cache.size <= MAX_ENTRIES[kind]) break
    if (e.local || e.status === 'loading' || e.status === 'pending') continue
    drop(kind, id)
    cache.delete(id)
  }
}
