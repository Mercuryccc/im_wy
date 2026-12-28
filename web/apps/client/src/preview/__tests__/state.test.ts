import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '@im/core'
import type { PdfSource } from '../state'

const h = vi.hoisted(() => ({ preview: vi.fn(), content: vi.fn(), range: vi.fn(), info: vi.fn(), desktop: false, ready: vi.fn() }))

vi.mock('../../client', () => ({ im: { files: { preview: h.preview, previewContent: h.content, previewRange: h.range, info: h.info } } }))
vi.mock('../../desktop/bridge', () => ({ isDesktop: () => h.desktop }))
vi.mock('../../desktop/external', () => ({ serverUrl: (path: string) => `https://im.test${path}` }))
vi.mock('../../im/session', async () => {
  const { ref } = await import('vue')
  return { activeConvId: ref(0), filesPath: ref('3'), noticesPath: ref(''), meId: ref(9), view: ref('files') }
})

const session = (await import('../../im/session')) as unknown as { filesPath: { value: string } }
vi.stubGlobal('fetch', h.ready)
const { ScriptMissing } = await import('../script')
const { FIRST_BYTES, POLL_MS, closePreview, jump, openPreview, openSource, pdfFailed, reasonText, reload, state, target } = await import('../state')
const { spaces } = await import('../../files/space-names')
const file = (name = 'a.docx') => ({ file: { id: 6001, name, size: 10 } })
const settle = () => vi.advanceTimersByTimeAsync(0)
/** jsdom 的 Blob 没有 text() 和 arrayBuffer()，浏览器都有：补上，内容一样。 */
const blobOf = (text: string) => Object.assign(new Blob([text]), { text: async () => text, arrayBuffer: async () => new TextEncoder().encode(text).buffer })
const fail = (status: number, code: string, details = {}) => new ApiError(status, code, '', details)

beforeEach(() => {
  vi.useFakeTimers()
  vi.clearAllMocks()
  h.content.mockResolvedValue(blobOf('你好'))
  h.range.mockResolvedValue({ data: new ArrayBuffer(8), total: 900, whole: false })
})
afterEach(() => {
  closePreview()
  vi.useRealTimers()
})

describe('在线预览', () => {
  it('打开出处：翻到那一页，大小另外取；换了文件以后晚到的不写进来；没有权限的说明原因', async () => {
    const source = { no: 1, file_id: 5601, file_name: '差旅费管理办法.pdf', space_id: 1, space_name: '本单位空间', page: 3, snippet: '' }
    let info!: (v: unknown) => void
    h.info.mockReturnValue(new Promise((r) => (info = r)))
    h.preview.mockResolvedValue({ kind: 'text', status: 'ready' })
    openSource(source)
    expect([target.value, jump.value]).toEqual([{ file: { id: 5601, name: '差旅费管理办法.pdf' }, info: '本单位空间', page: 3, library: true }, { page: 3 }])
    info({ id: 5601, name: '差旅费管理办法.pdf', size: 900, mime: 'application/pdf', sha256: '' })
    await settle()
    expect(target.value!.file).toEqual({ id: 5601, name: '差旅费管理办法.pdf', size: 900, mime: 'application/pdf' })
    // 本人的个人空间写“我的文件”
    spaces.value = [{ id: 1, kind: 'personal', name: '王强的个人空间', owner: { id: 9 } }] as never
    openSource({ ...source, page: undefined })
    expect(target.value!.info).toBe('我的文件')
    openPreview(file())
    info({ id: 5601, name: 'x', size: 1, mime: '' })
    await settle()
    expect([target.value!.file.id, jump.value]).toEqual([6001, undefined])
    h.info.mockRejectedValue(fail(404, 'not_found'))
    h.preview.mockRejectedValue(fail(404, 'not_found'))
    openSource(source)
    await settle()
    expect(state.value).toEqual({ at: 'gone', reason: '无权访问，或文件已删除' })
  })

  it('Office 转换中每 3 秒查一次，转换好了再取 PDF', async () => {
    h.preview.mockResolvedValueOnce({ kind: 'office', status: 'queued' }).mockResolvedValueOnce({ kind: 'office', status: 'converting' }).mockResolvedValue({ kind: 'office', status: 'ready' })
    openPreview(file())
    await settle()
    expect(state.value).toEqual({ at: 'converting', queued: true })
    await vi.advanceTimersByTimeAsync(POLL_MS - 1)
    expect(h.preview).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(1)
    expect(state.value).toEqual({ at: 'converting', queued: false })
    expect(h.range).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(POLL_MS)
    expect(state.value).toMatchObject({ at: 'pdf', converted: true, src: { total: 900 } })
  })

  it('PDF 先取开头一段，后面看到哪里取哪里；不知道总大小时整个取回', async () => {
    h.preview.mockResolvedValue({ kind: 'pdf', status: 'ready' })
    openPreview(file('a.pdf'))
    await settle()
    expect(h.range).toHaveBeenLastCalledWith(6001, 0, FIRST_BYTES)
    expect(h.content).not.toHaveBeenCalled()
    const src = (state.value as { src: PdfSource }).src
    const { signal } = new AbortController()
    await src.read(100, 200, signal)
    expect(h.range).toHaveBeenLastCalledWith(6001, 100, 200, signal)
    // 服务端没有按段返回：自己截出要的那段
    h.range.mockResolvedValueOnce({ data: new ArrayBuffer(900), total: 900, whole: true })
    expect((await src.read(100, 200, signal)).byteLength).toBe(100)

    h.range.mockResolvedValueOnce({ data: new ArrayBuffer(8), whole: false })
    reload()
    await settle()
    expect((state.value as { src: PdfSource }).src.total).toBe(6)
  })

  it('PDF 加了密码、损坏、中途断网分开说明', async () => {
    h.preview.mockResolvedValue({ kind: 'pdf', status: 'ready' })
    const open = async () => {
      reload()
      await settle()
    }
    openPreview(file('a.pdf'))
    await settle()
    pdfFailed('password')
    expect(state.value).toEqual({ at: 'none', reason: '这份 PDF 加了密码，不能在线预览' })
    // 已经说明过，晚到的结果不再改
    pdfFailed('broken')
    expect(state.value).toMatchObject({ reason: '这份 PDF 加了密码，不能在线预览' })
    await open()
    pdfFailed('broken')
    expect(state.value).toEqual({ at: 'none', reason: '文件是空的或已损坏，打不开' })
    await open()
    pdfFailed('network', new TypeError('offline'))
    expect(state.value.at).toBe('failed')
    await open()
    pdfFailed('network', fail(410, 'file_gone'))
    expect(state.value.at).toBe('gone')
    h.range.mockRejectedValueOnce(fail(416, 'range_not_satisfiable'))
    await open()
    expect(state.value).toMatchObject({ at: 'none', reason: '文件是空的或已损坏，打不开' })
  })

  it('预览的脚本加载不到：连得上服务器时提示刷新，连不上、服务器没就绪和桌面端按网络失败', async () => {
    h.preview.mockResolvedValue({ kind: 'pdf', status: 'ready' })
    const ready = async () => new Response(JSON.stringify({ status: 'ready' }))
    const result = async () => {
      openPreview(file('a.pdf'))
      await settle()
      expect(state.value.at).toBe('pdf')
      pdfFailed('network', new ScriptMissing())
      expect(state.value.at).not.toBe('pdf')
      await vi.waitFor(() => expect(state.value.at).not.toBe('loading'))
      return state.value.at
    }
    h.ready.mockImplementation(ready)
    expect(await result()).toBe('stale')
    expect(h.ready.mock.lastCall?.[0]).toBe('https://im.test/readyz')
    h.ready.mockRejectedValue(new TypeError('offline'))
    expect(await result()).toBe('failed')
    h.ready.mockImplementation(async () => new Response('{}', { status: 503 }))
    expect(await result()).toBe('failed')
    h.ready.mockImplementation(ready)
    h.desktop = true
    expect(await result()).toBe('failed')
    h.desktop = false
    // 等结果时已经关掉：不再显示
    openPreview(file('a.pdf'))
    await settle()
    pdfFailed('network', new ScriptMissing())
    closePreview()
    await settle()
    expect([target.value, state.value.at]).toEqual([undefined, 'loading'])
  })

  it('关掉或换到别的页面后不再查询', async () => {
    h.preview.mockResolvedValue({ kind: 'office', status: 'converting' })
    openPreview(file())
    await settle()
    session.filesPath.value = '3/880'
    expect(target.value).toBeUndefined()
    await vi.advanceTimersByTimeAsync(POLL_MS * 3)
    expect(h.preview).toHaveBeenCalledTimes(1)
  })

  it('文本按纯文本显示，超过 1 MB 说明只有前面一部分', async () => {
    h.preview.mockResolvedValue({ kind: 'text', status: 'ready', truncated: true })
    openPreview(file('a.txt'))
    await settle()
    expect(state.value).toEqual({ at: 'text', text: '你好', truncated: true })
  })

  it('打开另一个文件后，前一个回来得晚的结果不显示', async () => {
    let done!: (v: unknown) => void
    h.preview.mockReturnValueOnce(new Promise((r) => (done = r))).mockResolvedValueOnce({ kind: 'none', status: 'unsupported', reason: 'type_unsupported' })
    openPreview(file())
    openPreview(file('b.zip'))
    await settle()
    done({ kind: 'text', status: 'ready' })
    await settle()
    expect(state.value).toEqual({ at: 'none', reason: '暂不支持预览' })
  })

  it('不能预览、没有权限、过期和网络问题分开说明；网络问题可以重试', async () => {
    h.preview.mockResolvedValueOnce({ kind: 'office', status: 'failed', reason: 'convert_timeout' })
    openPreview(file())
    await settle()
    expect(state.value).toMatchObject({ at: 'none', reason: reasonText('convert_timeout') })
    for (const [err, at] of [
      [fail(404, 'not_found'), 'gone'],
      [fail(410, 'file_gone'), 'gone'],
      [fail(409, 'preview_unavailable', { reason: 'too_large' }), 'none'],
      [new TypeError('offline'), 'failed'],
    ] as const) {
      h.preview.mockRejectedValueOnce(err)
      reload()
      await settle()
      expect(state.value.at).toBe(at)
    }
    h.preview.mockResolvedValueOnce({ kind: 'text', status: 'ready' })
    reload()
    await settle()
    expect(state.value.at).toBe('text')
  })
})
