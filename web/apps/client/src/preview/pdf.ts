/**
 * 打开 PDF（PDF.js）。这个文件只在打开 PDF 预览时才加载。
 *
 * - 用兼容版（legacy）：桌面端的 WebView2 可能比浏览器旧。
 * - 不执行 PDF 里的脚本：PDF.js 只有在接上 pdf.sandbox 时才执行，这里没有接，也没有打包；不显示 XFA 表单。
 *   这个版本已经没有 isEvalSupported 选项，代码里不用 eval（assets.test.ts 检查）。
 * - 大文件只取看到的部分：不预读，缺哪段向 PdfSource 要哪段。
 */
import {
  AnnotationMode,
  PDFDataRangeTransport,
  PasswordException,
  PixelsPerInch,
  RenderingCancelledException,
  TextLayer,
  VerbosityLevel,
  getDocument,
  version,
} from 'pdfjs-dist/legacy/build/pdf.mjs'
import type { PDFDocumentProxy, PDFPageProxy } from 'pdfjs-dist/legacy/build/pdf.mjs'
import { safeHref } from '../notices/body'
import { startPdfWorker } from './pdf-worker'
import { ScriptMissing } from './script'
import type { PdfProblem, PdfSource } from './state'

export { AnnotationMode, RenderingCancelledException, TextLayer }
export type { PDFDocumentProxy, PDFPageProxy }

/** 100% 时每个 PDF 单位（1/72 英寸）是多少 CSS 像素。 */
export const CSS_UNITS = PixelsPerInch.PDF_TO_CSS_UNITS
/**
 * 每次最少取多少。打开时 PDF.js 要数到最后一页，有的文件（扫描件多见）每页的信息夹在图片中间，
 * 块大了就等于把整个文件取回来；连续的块会合并成一次请求，块小不会让看图变慢。
 */
const CHUNK = 64 * 1024
const RETRY_MS = [1000, 3000]

export interface OpenedPdf {
  doc: PDFDocumentProxy
  close(): void
}

class SourceTransport extends PDFDataRangeTransport {
  private readonly stop = new AbortController()

  constructor(
    private readonly src: PdfSource,
    private readonly onFail: (e: unknown) => void,
  ) {
    super(src.total, new Uint8Array(src.first.slice(0)))
  }

  override requestDataRange(begin: number, end: number): void {
    void this.fetch(begin, end)
  }

  override abort(): void {
    this.stop.abort()
  }

  private async fetch(begin: number, end: number): Promise<void> {
    const { signal } = this.stop
    for (let i = 0; !signal.aborted; i++) {
      try {
        const data = await this.src.read(begin, end, signal)
        if (!signal.aborted) this.onDataRange(begin, new Uint8Array(data))
        return
      } catch (e) {
        if (signal.aborted) return
        // 只有网络断开才值得再试；服务端说不行（没有权限、已过期）马上停
        const wait = e instanceof TypeError ? RETRY_MS[i] : undefined
        if (wait === undefined) return this.onFail(e)
        await new Promise((r) => setTimeout(r, wait))
      }
    }
  }
}

/** 文件打不开的原因。 */
export function problemOf(e: unknown): PdfProblem {
  return e instanceof PasswordException ? 'password' : 'broken'
}

/** onFail：取不到内容（网络、权限），或解析的脚本没有加载到。文件本身打不开时抛错，用 problemOf 看原因。 */
export async function openPdf(src: PdfSource, onFail: (e: unknown) => void): Promise<OpenedPdf> {
  const { worker, stop } = startPdfWorker(() => onFail(new ScriptMissing('PDF worker')), () => onFail(new TypeError('PDF worker')))
  const base = new URL(`${import.meta.env.BASE_URL}pdfjs/${version}/`, document.baseURI).href
  const whole = src.first.byteLength >= src.total
  const transport = whole ? undefined : new SourceTransport(src, onFail)
  const task = getDocument({
    ...(transport ? { range: transport, rangeChunkSize: CHUNK } : { data: new Uint8Array(src.first.slice(0)) }),
    worker,
    disableStream: true,
    disableAutoFetch: true,
    enableXfa: false,
    disableWorkerRendering: true,
    cMapUrl: `${base}cmaps/`,
    standardFontDataUrl: `${base}standard_fonts/`,
    iccUrl: `${base}iccs/`,
    wasmUrl: `${base}wasm/`,
    verbosity: VerbosityLevel.ERRORS,
  })
  const close = () => {
    transport?.abort()
    void task.destroy().finally(stop)
  }
  try {
    return { doc: await task.promise, close }
  } catch (e) {
    close()
    throw e
  }
}

export interface PdfLink {
  /** 在页面上的位置，都是百分数。 */
  box: { left: string; top: string; width: string; height: string }
  /** 外部链接；和公告正文同一条规则，只有 http、https。 */
  href?: string
  /** 跳到这份文件里的位置。 */
  dest?: unknown
}

/** 页面上能点的链接；打开附件、运行程序、执行脚本等动作都不做成链接。 */
export async function pageLinks(page: PDFPageProxy): Promise<PdfLink[]> {
  const view = page.getViewport({ scale: 1 })
  const out: PdfLink[] = []
  for (const a of await page.getAnnotations({ intent: 'display' })) {
    if (a.subtype !== 'Link') continue
    const href = safeHref(a.url ?? null)
    if (!href && !a.dest) continue
    const [x1, y1] = view.convertToViewportPoint(a.rect[0], a.rect[1]) as [number, number]
    const [x2, y2] = view.convertToViewportPoint(a.rect[2], a.rect[3]) as [number, number]
    const share = (v: number, all: number) => `${(v / all) * 100}%`
    out.push({
      box: {
        left: share(Math.min(x1, x2), view.width),
        top: share(Math.min(y1, y2), view.height),
        width: share(Math.abs(x2 - x1), view.width),
        height: share(Math.abs(y2 - y1), view.height),
      },
      ...(href ? { href } : { dest: a.dest }),
    })
  }
  return out
}

/** 文件内链接指向第几页（从 1 数）；目标不存在时为 undefined。 */
export async function destPage(doc: PDFDocumentProxy, dest: unknown): Promise<number | undefined> {
  try {
    const to = typeof dest === 'string' ? await doc.getDestination(dest) : dest
    if (!Array.isArray(to)) return undefined
    const index = typeof to[0] === 'number' ? to[0] : await doc.getPageIndex(to[0])
    return index >= 0 && index < doc.numPages ? index + 1 : undefined
  } catch {
    return undefined
  }
}
