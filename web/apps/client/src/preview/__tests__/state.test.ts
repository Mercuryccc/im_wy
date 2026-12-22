import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError } from '@im/core'

const h = vi.hoisted(() => ({ preview: vi.fn(), content: vi.fn() }))

vi.mock('../../client', () => ({ im: { files: { preview: h.preview, previewContent: h.content } } }))
vi.mock('../../im/session', async () => {
  const { ref } = await import('vue')
  return { activeConvId: ref(0), filesPath: ref('3'), noticesPath: ref(''), meId: ref(9), view: ref('files') }
})

const session = (await import('../../im/session')) as unknown as { filesPath: { value: string } }
const { POLL_MS, closePreview, openPreview, reasonText, reload, state, target } = await import('../state')
const file = (name = 'a.docx') => ({ file: { id: 6001, name, size: 10 } })
const settle = () => vi.advanceTimersByTimeAsync(0)
/** jsdom 的 Blob 没有 text() 和 arrayBuffer()，浏览器都有：补上，内容一样。 */
const blobOf = (text: string) => Object.assign(new Blob([text]), { text: async () => text, arrayBuffer: async () => new TextEncoder().encode(text).buffer })
const fail = (status: number, code: string, details = {}) => new ApiError(status, code, '', details)

beforeEach(() => {
  vi.useFakeTimers()
  vi.clearAllMocks()
  h.content.mockResolvedValue(blobOf('你好'))
})
afterEach(() => {
  closePreview()
  vi.useRealTimers()
})

describe('在线预览', () => {
  it('Office 转换中每 3 秒查一次，转换好了再取 PDF', async () => {
    h.preview.mockResolvedValueOnce({ kind: 'office', status: 'queued' }).mockResolvedValueOnce({ kind: 'office', status: 'converting' }).mockResolvedValue({ kind: 'office', status: 'ready' })
    openPreview(file())
    await settle()
    expect(state.value).toEqual({ at: 'converting', queued: true })
    await vi.advanceTimersByTimeAsync(POLL_MS - 1)
    expect(h.preview).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(1)
    expect(state.value).toEqual({ at: 'converting', queued: false })
    expect(h.content).not.toHaveBeenCalled()
    await vi.advanceTimersByTimeAsync(POLL_MS)
    expect(state.value).toMatchObject({ at: 'pdf', converted: true })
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
