/**
 * 文件、图片消息和传输列表的显示规则（纯函数，浏览器端、桌面端共用）：
 * 能不能按图片发、图片在消息流里显示多大、速度与剩余时间、上传卡片（原型 FileTransfer 的 .xf）与传输列表的状态文字，
 * 以及收藏表情能收哪些图片、表情消息显示多大。
 */
import { StickerMaxBytes, StickerMaxEdge } from '@im/protocol'
import { interruptReason, type DownloadSnapshot } from './download'
import { plainName } from './file-name'
import { formatClock, formatFileSize } from './present'
import { fileExtension, type UploadSnapshot } from './upload'

/** 能按图片消息发送的格式（messages.md「image」）；其他格式按文件发送。 */
export const IMAGE_EXTENSIONS: readonly string[] = ['jpg', 'jpeg', 'png', 'gif', 'webp', 'bmp']

const IMAGE_MIME = /^image\/(jpeg|png|gif|webp|bmp)$/i

/** 按扩展名判断能否按图片发送；没有扩展名时看 MIME（粘贴的截图）。 */
export function isImageFile(name: string, mime?: string): boolean {
  const ext = fileExtension(name)
  if (ext) return IMAGE_EXTENSIONS.includes(ext)
  return !!mime && IMAGE_MIME.test(mime)
}

/** 收藏表情收的格式（stickers.md：GIF、PNG、JPG、WebP，不超过 1 MB）。 */
export const STICKER_EXTENSIONS: readonly string[] = ['gif', 'png', 'jpg', 'jpeg', 'webp']

/** 表情消息按原图显示，缩进这个框（原型没画，待确认；比图片消息小，和文字气泡放在一起不突兀）。 */
export const STICKER_BOX = { width: 160, height: 160 } as const

/** 本机图片能不能加进收藏表情；能加时为 undefined，否则是给用户看的原因。 */
export function stickerProblem(name: string, size: number, mime?: string): string | undefined {
  const ext = fileExtension(name)
  const ok = ext ? STICKER_EXTENSIONS.includes(ext) : !!mime && /^image\/(gif|png|jpeg|webp)$/i.test(mime)
  if (!ok) return '只能添加 GIF、PNG、JPG 或 WebP 图片'
  if (size > StickerMaxBytes) return `表情图片不能超过 ${formatFileSize(StickerMaxBytes)}`
  if (size <= 0) return '图片是空的'
  return undefined
}

/** 加表情、发表情时服务端因为宽或高太大不收：给用户看的原因；details 是错误里的，别的原因为 undefined。 */
export function stickerSizeError(details: Record<string, unknown> | undefined): string | undefined {
  return Object.values(details?.fields ?? {}).includes('too_large_dimensions') ? `图片太大，宽和高都不能超过 ${StickerMaxEdge} 像素` : undefined
}

/** 消息里的文件：图片、文件、表情消息的文件引用；其他类型或内容不完整时为 undefined。 */
export interface MessageFile {
  kind: 'image' | 'file' | 'sticker'
  /** 文件 ID；0 表示降级期间发的文件还没补传（offline.md）。 */
  id: number
  name: string
  size: number
  mime?: string
  /** 图片、表情的原图尺寸（发送端填写，用于加载前占位）。 */
  width?: number
  height?: number
}

export function messageFile(kind: string, content: unknown): MessageFile | undefined {
  if (kind !== 'image' && kind !== 'file' && kind !== 'sticker') return undefined
  const c = (content ?? {}) as { file?: { id?: unknown; name?: unknown; size?: unknown; mime?: unknown }; width?: unknown; height?: unknown }
  const f = c.file
  if (!f || typeof f !== 'object' || typeof f.id !== 'number') return undefined
  const out: MessageFile = {
    kind,
    id: f.id,
    name: typeof f.name === 'string' ? plainName(f.name) : '',
    size: typeof f.size === 'number' ? f.size : 0,
  }
  if (typeof f.mime === 'string') out.mime = f.mime
  if (kind !== 'file') {
    if (typeof c.width === 'number' && c.width > 0) out.width = c.width
    if (typeof c.height === 'number' && c.height > 0) out.height = c.height
  }
  return out
}

/** 图片在消息流里的最大显示尺寸：原型 .pic 宽 384、内边距 12，图片区 360。 */
export const IMAGE_BOX = { width: 360, height: 360 } as const

/**
 * 图片显示尺寸：按原图比例缩进 box，不放大；特别细长的图片短边至少 minSide（多出的部分裁掉显示）。
 * 不知道原图尺寸时返回 undefined，界面先用默认占位，图片加载后按实际大小显示。
 */
export function fitImage(
  width: number | undefined,
  height: number | undefined,
  box: { width: number; height: number } = IMAGE_BOX,
  minSide = 48,
): { width: number; height: number } | undefined {
  if (!width || !height || width <= 0 || height <= 0) return undefined
  const scale = Math.min(1, box.width / width, box.height / height)
  return {
    width: Math.min(box.width, Math.max(minSide, Math.round(width * scale))),
    height: Math.min(box.height, Math.max(minSide, Math.round(height * scale))),
  }
}

/** 传输速度，如“46 MB/s”“820 KB/s”。 */
export function formatSpeed(bytesPerSecond: number): string {
  if (!bytesPerSecond || bytesPerSecond < 0) return '0 KB/s'
  const kb = bytesPerSecond / 1024
  if (kb < 1024) return `${Math.max(1, Math.round(kb))} KB/s`
  const mb = kb / 1024
  return mb < 10 ? `${Number(mb.toFixed(1))} MB/s` : `${Math.round(mb)} MB/s`
}

/** 剩余时间，如“约剩 30 秒”“约剩 5 分钟”“约剩 1 小时 20 分”；不知道时为空。 */
export function formatEta(seconds: number | undefined): string {
  if (seconds === undefined || !Number.isFinite(seconds) || seconds < 0) return ''
  const s = Math.ceil(seconds)
  if (s < 60) return `约剩 ${Math.max(1, s)} 秒`
  if (s < 3600) return `约剩 ${Math.ceil(s / 60)} 分钟`
  const h = Math.floor(s / 3600)
  const m = Math.ceil((s % 3600) / 60)
  return m ? `约剩 ${h} 小时 ${m} 分` : `约剩 ${h} 小时`
}

function percentOf(part: number, total: number): number {
  if (!total) return 0
  // 先乘再除：58 MB / 100 MB 按 0.58 × 100 算会因浮点误差得到 57
  return Math.min(100, Math.floor((part * 100) / total))
}

/** 上传卡片和传输列表要显示的东西。 */
export interface UploadView {
  /** 进度条百分比（已传的字节）。 */
  percent: number
  /** 进度条语气：传输中为空（品牌蓝）；手动暂停、排队为 s-neu；网络中断为 s-warn；失败为 s-bad。 */
  tone: '' | 's-neu' | 's-warn' | 's-bad'
  /** 进度条右侧的“已传 / 总大小”，如“1.9 GB / 3.2 GB”。 */
  amount: string
  /** 卡片底栏的状态文字。 */
  text: string
  /** 状态文字的语气：ok 完成、wn 警示、bad 失败。 */
  textTone: '' | 'ok' | 'wn' | 'bad'
  /** 底栏的主操作。 */
  action: 'pause' | 'resume' | 'retry' | undefined
  actionLabel: string
  canCancel: boolean
  /** 传输列表里的一行小字，如“58% · 46 MB/s”“秒传 · 09:41”。 */
  listText: string
  /** 进行中（含暂停、中断、失败）还是已完成；取消的不显示。 */
  group: 'active' | 'done' | 'hidden'
}

/** 上传任务的显示：文字照原型 FileTransfer（“58% · 46 MB/s · 约剩 30 秒”“已暂停 · 58%”“网络中断，已暂停在 37%”…）。 */
export function uploadView(s: UploadSnapshot): UploadView {
  const percent = percentOf(s.sent, s.size)
  const amount = `${formatFileSize(s.sent) || '0 B'} / ${formatFileSize(s.size)}`
  const base: UploadView = {
    percent,
    tone: '',
    amount,
    text: '',
    textTone: '',
    action: undefined,
    actionLabel: '',
    canCancel: true,
    listText: '',
    group: 'active',
  }
  switch (s.phase) {
    case 'queued':
      return { ...base, tone: 's-neu', text: '等待上传', listText: '等待上传' }
    case 'hashing': {
      const p = percentOf(s.hashed, s.size)
      return { ...base, tone: 's-neu', text: `正在计算校验值 ${p}%`, listText: `计算校验值 ${p}%` }
    }
    case 'uploading': {
      const speed = s.speed > 0 ? formatSpeed(s.speed) : ''
      const eta = s.speed > 0 ? formatEta(s.eta) : ''
      const head = s.resumedFrom > 0 ? `从断点 ${percentOf(s.resumedFrom, s.size)}% 继续` : `${percent}%`
      return {
        ...base,
        text: [head, speed, eta].filter(Boolean).join(' · '),
        action: 'pause',
        actionLabel: '暂停',
        listText: [`${percent}%`, speed].filter(Boolean).join(' · '),
      }
    }
    case 'completing':
      return { ...base, percent: 100, text: '服务器正在校验文件…', canCancel: false, listText: '服务器正在校验' }
    case 'paused':
      return { ...base, tone: 's-neu', text: `已暂停 · ${percent}%`, action: 'resume', actionLabel: '继续', listText: `已暂停 · ${percent}%` }
    case 'interrupted': {
      // 按当前进度写：中断后还在路上的块可能又传完了几块，和进度条保持一致
      const text = `网络中断，已暂停在 ${percent}%`
      return { ...base, tone: 's-warn', text, textTone: 'wn', action: 'resume', actionLabel: '继续上传', listText: text }
    }
    case 'failed': {
      const text = s.error || '上传失败'
      return { ...base, tone: 's-bad', text, textTone: 'bad', action: 'retry', actionLabel: '重试', listText: text }
    }
    case 'done': {
      const at = s.finishedAt ? formatClock(s.finishedAt) : ''
      return {
        ...base,
        percent: 100,
        amount: formatFileSize(s.size),
        text: s.instant ? '秒传完成（服务器已有相同文件）' : '上传完成',
        textTone: 'ok',
        canCancel: false,
        listText: s.instant ? ['秒传', at].filter(Boolean).join(' · ') : ['已发送', formatFileSize(s.size), at].filter(Boolean).join(' · '),
        group: 'done',
      }
    }
    default:
      return { ...base, canCancel: false, group: 'hidden' }
  }
}

/** 桌面端的下载在传输列表里要显示的东西，和上传的写法一致。 */
export interface DownloadView {
  percent: number
  tone: UploadView['tone']
  text: string
  warn: boolean
  group: 'active' | 'done' | 'hidden'
  /** 能接着下：“继续”或“重试”。 */
  resumeLabel?: string
  canCancel: boolean
}

/** errorText 把失败的原因写成给用户看的话。 */
export function downloadView(s: DownloadSnapshot, errorText: (e: unknown) => string): DownloadView {
  const percent = percentOf(s.received, s.size)
  const base: DownloadView = { percent, tone: '', text: '', warn: false, group: 'active', canCancel: true }
  switch (s.phase) {
    case 'queued':
      return { ...base, tone: 's-neu', text: '等待下载' }
    case 'running':
      return { ...base, text: [`${percent}%`, s.speed > 0 ? formatSpeed(s.speed) : ''].filter(Boolean).join(' · ') }
    case 'checking':
      return { ...base, percent: 100, text: '正在核对文件', canCancel: false }
    case 'interrupted':
      return { ...base, tone: 's-warn', text: `${interruptReason(s)}，已暂停在 ${percent}%`, warn: true, resumeLabel: '继续' }
    case 'failed':
      return { ...base, tone: 's-bad', text: errorText(s.error), warn: true, resumeLabel: '重试' }
    case 'done':
      return { ...base, percent: 100, text: downloadListText(s.size, s.finishedAt ?? s.createdAt, '已接收'), group: 'done', canCancel: false }
    default:
      return { ...base, group: 'hidden', canCancel: false }
  }
}

/** 下载记录在传输列表里的一行小字，如“已开始下载 · 1.6 GB · 09:22”；桌面端下载到本机后 label 是“已接收”。 */
export function downloadListText(size: number, at: number, label = '已开始下载'): string {
  return [label, formatFileSize(size), formatClock(at)].filter(Boolean).join(' · ')
}
