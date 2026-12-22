// @vitest-environment node
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { PdfSource } from '../state'

// 测试里没有浏览器的 Worker，让 PDF.js 在当前线程里解析
vi.mock('../pdf-worker', async () => {
  const { PDFWorker, VerbosityLevel } = await import('pdfjs-dist/legacy/build/pdf.mjs')
  return {
    startPdfWorker: () => {
      const worker = new PDFWorker({ verbosity: VerbosityLevel.ERRORS })
      return { worker, stop: () => worker.destroy() }
    },
  }
})
const { destPage, openPdf, pageLinks, problemOf } = await import('../pdf')
vi.stubGlobal('document', { baseURI: 'http://localhost/' })

/** 拼一份最小的 PDF；objects 从 1 号对象开始。 */
function pdf(objects: string[], trailer = ''): ArrayBuffer {
  let out = '%PDF-1.7\n'
  const at = objects.map((body, i) => {
    const pos = out.length
    out += `${i + 1} 0 obj\n${body}\nendobj\n`
    return pos
  })
  const xref = out.length
  out += `xref\n0 ${objects.length + 1}\n0000000000 65535 f \n${at.map((n) => `${String(n).padStart(10, '0')} 00000 n \n`).join('')}`
  out += `trailer\n<< /Size ${objects.length + 1} /Root 1 0 R ${trailer} >>\nstartxref\n${xref}\n%%EOF`
  return new TextEncoder().encode(out).buffer
}
const link = (action: string, x: number) => `<< /Type /Annot /Subtype /Link /Rect [${x} 100 ${x + 20} 150] ${action} >>`
const uri = (s: string) => `/A << /S /URI /URI (${s}) >>`
const two = (annots: string[], root = '') =>
  pdf([`<< /Type /Catalog /Pages 2 0 R ${root} >>`, '<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 >>', `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Annots [${annots.join(' ')}] >>`, '<< /Type /Page /Parent 2 0 R /MediaBox [0 0 400 200] >>'])

const source = (data: ArrayBuffer): PdfSource => ({ first: data, total: data.byteLength, read: () => Promise.reject(new Error('已经取全')) })
const opened: Array<{ close(): void }> = []
async function open(src: PdfSource, onFail = vi.fn()) {
  const pdf = await openPdf(src, onFail)
  opened.push(pdf)
  return pdf.doc
}
afterEach(() => opened.splice(0).forEach((p) => p.close()))

describe('打开 PDF', () => {
  it('加了密码、损坏的分得出来', async () => {
    const zeros = '0'.repeat(64)
    const locked = pdf(
      ['<< /Type /Catalog /Pages 2 0 R >>', '<< /Type /Pages /Kids [] /Count 0 >>', `<< /Filter /Standard /V 1 /R 2 /P -4 /O <${zeros}> /U <${zeros}> >>`],
      `/Encrypt 3 0 R /ID [<${'1'.repeat(32)}> <${'1'.repeat(32)}>]`,
    )
    expect(problemOf(await open(source(locked)).catch((e: unknown) => e))).toBe('password')
    const junk = new TextEncoder().encode('这不是 PDF'.repeat(50)).buffer
    expect(problemOf(await open(source(junk)).catch((e: unknown) => e))).toBe('broken')
  })

  it('链接只有 http、https 和文件内跳转；执行脚本、运行程序、其他协议都不能点', async () => {
    const doc = await open(
      source(
        two(
          [
            link(uri('https://example.com/a'), 0),
            link(uri('javascript:alert\\(1\\)'), 20),
            link(uri('ftp://example.com/x'), 40),
            link(uri('mailto:a@example.com'), 60),
            link('/A << /S /JavaScript /JS (app.alert\\(1\\)) >>', 80),
            link('/A << /S /Launch /F (calc.exe) >>', 100),
            link('/Dest [4 0 R /Fit]', 120),
          ],
          '/OpenAction << /S /JavaScript /JS (app.alert\\(1\\)) >>',
        ),
      ),
    )
    const links = await pageLinks(await doc.getPage(1))
    expect(links.map((l) => l.href ?? 'dest')).toEqual(['https://example.com/a', 'dest'])
    expect(links[0]?.box).toEqual({ left: '0%', top: '25%', width: '10%', height: '25%' })
    expect(await destPage(doc, links[1]?.dest)).toBe(2)
    expect(await destPage(doc, '没有这个位置')).toBeUndefined()
  })

  it('大文件只取要看的部分；网络断开再试，服务端拒绝马上停', async () => {
    // 前后两页之间隔着 4 MB 没有用到的内容
    const pad = `<< /Length ${4 << 20} >>\nstream\n${' '.repeat(4 << 20)}\nendstream`
    const data = pdf(['<< /Type /Catalog /Pages 2 0 R >>', '<< /Type /Pages /Kids [3 0 R 5 0 R] /Count 2 >>', '<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] >>', pad, '<< /Type /Page /Parent 2 0 R /MediaBox [0 0 400 200] >>'])
    let got = 0
    let offline = true
    const read = vi.fn(async (begin: number, end: number) => {
      if (offline) {
        offline = false
        throw new TypeError('offline')
      }
      got += end - begin
      return data.slice(begin, end)
    })
    const doc = await open({ first: data.slice(0, 1 << 20), total: data.byteLength, read })
    expect((await doc.getPage(2)).view).toEqual([0, 0, 400, 200])
    expect(got).toBeGreaterThan(0)
    expect(got).toBeLessThan(2 << 20)

    const onFail = vi.fn()
    const denied = Object.assign(new Error('gone'), { code: 'file_gone' })
    void open({ first: data.slice(0, 1 << 20), total: data.byteLength, read: () => Promise.reject(denied) }, onFail).catch(() => {})
    await vi.waitFor(() => expect(onFail).toHaveBeenCalledWith(denied))
  })
})
