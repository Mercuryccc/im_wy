/**
 * 在线预览（files.md「GET preview」）：先问预览状态，Office 还在转换时每 3 秒再问一次，能看了再取内容。
 * 内容只放在内存里，关掉就释放；不能预览时说明原因，留下载入口。
 */
import { shallowRef, watch } from 'vue'
import { ApiError, probeServer } from '@im/core'
import type { AISource, FileRef } from '@im/protocol'
import { im } from '../client'
import { isDesktop } from '../desktop/bridge'
import { serverUrl } from '../desktop/external'
import { mainImage } from '../im/image-bytes'
import { activeConvId, filesPath, meId, noticesPath, view } from '../im/session'
import { ScriptMissing } from './script'

export interface PreviewTarget {
  file: FileRef
  /** 标题下面的一行：在哪里、谁什么时候改的。 */
  info?: string
  /** 出处所在的空间：显示时才定怎么写，空间列表晚到也跟着变。 */
  space?: { id: number; name: string }
  /** “第 3 版”；聊天文件没有。 */
  version?: string
  /** 打开后翻到第几页，从 1 数。 */
  page?: number
  /** 文件库里的文件：可以让 AI 只就它回答。 */
  library?: boolean
}

export type PreviewState =
  | { at: 'loading' }
  /** 还在服务器上转换。 */
  | { at: 'converting'; queued: boolean }
  | { at: 'image'; url: string }
  | { at: 'text'; text: string; truncated: boolean }
  /** PDF 原文件，或 Office 转换后的 PDF。 */
  | { at: 'pdf'; src: PdfSource; converted: boolean }
  /** 不能预览，只能下载；tip 是说明，没有时写“请下载查看”。 */
  | { at: 'none'; reason: string; tip?: string }
  /** 没有取到，可以重试。 */
  | { at: 'failed'; reason: string }
  | { at: 'gone'; reason: string }
  /** 服务器升级过，这个页面要的脚本已经没有了：重试没有用，刷新才行。 */
  | { at: 'stale' }

/** PDF 内容：先取到开头一段，其余看到哪里取到哪里。 */
export interface PdfSource {
  first: ArrayBuffer
  /** 整个文件的大小；和 first 一样大时已经取全。 */
  total: number
  read(begin: number, end: number, signal: AbortSignal): Promise<ArrayBuffer>
}

export type PdfProblem = 'password' | 'broken' | 'network'

export const POLL_MS = 3000
/** 第一次取多少：小文件一次取完，大文件够认出 PDF。 */
export const FIRST_BYTES = 1024 * 1024

export const target = shallowRef<PreviewTarget>()
export const state = shallowRef<PreviewState>({ at: 'loading' })

/** 要翻到的页；PDF 打开后翻过去，开着时改了马上翻。 */
export const jump = shallowRef<{ page: number }>()

const BROKEN = '文件是空的或已损坏，打不开'
const BROKEN_TIP = '可以下载后用其他软件试试，或请上传的人重新上传'

let token = 0
let timer: ReturnType<typeof setTimeout> | undefined

/** 不能预览的原因；文案以“暂不支持预览，请下载查看”为准，能说清楚的多说一句。 */
export function reasonText(reason: string | undefined): string {
  switch (reason) {
    case 'too_large':
      return '文件超过 100 MB，暂不支持预览'
    case 'unsafe_type':
      return '网页类文件不在这里显示'
    case 'convert_failed':
    case 'convert_timeout':
      return '转换没有成功，暂不支持预览'
    default:
      return '暂不支持预览'
  }
}

function release(): void {
  clearTimeout(timer)
  if (state.value.at === 'image') URL.revokeObjectURL(state.value.url)
}

function show(next: PreviewState): void {
  release()
  state.value = next
}

/** 脚本没有加载到：连得上服务器就是页面旧了，连不上才算网络问题。桌面端的脚本在安装包里，和服务器升级无关。 */
async function scriptMissing(mine: number): Promise<void> {
  show({ at: 'loading' })
  const stale = !isDesktop() && (await probeServer(serverUrl('/readyz'))) === 'ready'
  if (mine === token) show(stale ? { at: 'stale' } : { at: 'failed', reason: '网络连接失败，没有取到文件' })
}

function onError(e: unknown, mine: number): void {
  if (e instanceof ScriptMissing) return void scriptMissing(mine)
  const code = e instanceof ApiError ? e.code : ''
  if (code === 'preview_not_ready') {
    // 状态和内容之间又变了：继续等
    timer = setTimeout(() => void load(mine), POLL_MS)
  } else if (code === 'preview_unavailable') show({ at: 'none', reason: reasonText(String((e as ApiError).details.reason ?? '')) })
  else if (code === 'range_not_satisfiable') show({ at: 'none', reason: BROKEN, tip: BROKEN_TIP })
  else if (code === 'file_gone') show({ at: 'gone', reason: '文件已过保留期，不能再查看' })
  else if (code === 'not_found') show({ at: 'gone', reason: '无权访问，或文件已删除' })
  else show({ at: 'failed', reason: '网络连接失败，没有取到文件' })
}

async function pdfSource(id: number): Promise<PdfSource> {
  const read: PdfSource['read'] = async (begin, end, signal) => {
    const part = await im.files.previewRange(id, begin, end, signal)
    return part.whole ? part.data.slice(begin, end) : part.data
  }
  const part = await im.files.previewRange(id, 0, FIRST_BYTES)
  if (part.total !== undefined) return { first: part.data, total: part.total, read }
  // 不知道总大小就没法分段：整个取回来
  const first = await (await im.files.previewContent(id)).arrayBuffer()
  return { first, total: first.byteLength, read }
}

/** PDF 打不开，或看到一半取不到后面的内容。 */
export function pdfFailed(problem: PdfProblem, error?: unknown): void {
  const now = state.value
  if (now.at !== 'pdf') return
  if (problem === 'password') show({ at: 'none', reason: '这份 PDF 加了密码，不能在线预览' })
  else if (problem === 'broken') show(now.converted ? { at: 'none', reason: reasonText('convert_failed') } : { at: 'none', reason: BROKEN, tip: BROKEN_TIP })
  else onError(error, token)
}

async function load(mine: number): Promise<void> {
  const id = target.value?.file.id
  if (!id) return
  try {
    const p = await im.files.preview(id)
    if (mine !== token) return
    if (p.status === 'queued' || p.status === 'converting') {
      show({ at: 'converting', queued: p.status === 'queued' })
      timer = setTimeout(() => void load(mine), POLL_MS)
      return
    }
    if (p.status !== 'ready') return show({ at: 'none', reason: reasonText(p.reason) })
    if (p.kind === 'pdf' || p.kind === 'office') {
      const src = await pdfSource(id)
      if (mine === token) show({ at: 'pdf', src, converted: p.kind === 'office' })
      return
    }
    const blob = await im.files.previewContent(id)
    const text = p.kind === 'text' ? await blob.text() : ''
    const shown = p.kind === 'image' ? await mainImage(blob) : blob
    if (mine !== token) return
    if (p.kind === 'text') show({ at: 'text', text, truncated: !!p.truncated })
    else if (p.kind === 'image') show({ at: 'image', url: URL.createObjectURL(shown) })
    else show({ at: 'none', reason: reasonText(undefined) })
  } catch (e) {
    if (mine === token) onError(e, mine)
  }
}

export function reload(): void {
  show({ at: 'loading' })
  void load(++token)
}

export function openPreview(next: PreviewTarget): void {
  target.value = next
  jump.value = next.page ? { page: next.page } : undefined
  reload()
}

/** 打开知识库回答的出处，翻到那一页。出处里没有大小和类型，另外取；没有权限的由预览说明。 */
export function openSource(s: AISource): void {
  const next: PreviewTarget = { file: { id: s.file_id, name: s.file_name }, space: { id: s.space_id, name: s.space_name }, page: s.page, library: true }
  openPreview(next)
  im.files.info(s.file_id).then(
    ({ id, name, size, mime }) => {
      if (target.value === next) target.value = { ...next, file: { id, name, size, mime } }
    },
    () => undefined,
  )
}

export function closePreview(): void {
  token++
  target.value = undefined
  show({ at: 'loading' })
}

// 换到别的页面、别的会话，或退出登录：预览一起关掉
watch([view, activeConvId, filesPath, noticesPath, meId], () => target.value && closePreview(), { flush: 'sync' })
