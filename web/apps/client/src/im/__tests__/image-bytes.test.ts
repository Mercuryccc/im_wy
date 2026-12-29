// @vitest-environment node
// jsdom 的 Blob 读不出内容，认不了格式
import { afterEach, describe, expect, it, vi } from 'vitest'

const h = vi.hoisted(() => ({ avatar: vi.fn(), preview: vi.fn(), content: vi.fn() }))
vi.mock('../../client', () => ({ im: { org: { avatar: h.avatar }, files: { preview: h.preview, previewContent: h.content } } }))
vi.mock('../../desktop/bridge', () => ({ isDesktop: () => false }))
vi.mock('../../desktop/external', () => ({ serverUrl: (path: string) => path }))
vi.mock('../session', async () => {
  const { ref } = await import('vue')
  return { activeConvId: ref(0), filesPath: ref(''), noticesPath: ref(''), meId: ref(9), view: ref('files') }
})

const blobs = new Map<string, Blob>()
URL.createObjectURL = (blob) => (blobs.set(`blob:${blobs.size + 1}`, blob as Blob), `blob:${blobs.size}`)
URL.revokeObjectURL = (url) => void blobs.delete(url)
const { mainImage } = await import('../image-bytes')
const { avatarUrl, clearAvatars } = await import('../avatar')
const { closePreview, openPreview, state } = await import('../../preview/state')

const blobOf = (s: string, type = 'image/jpeg') => new Blob([Uint8Array.from(s, (c) => c.charCodeAt(0))], { type })
const read = async (blob: Blob | undefined) => String.fromCharCode(...new Uint8Array(await blob!.arrayBuffer()))
/** 主图带一个附加图的标记，前后还有 EXIF、别的 APP2 段，和画面数据里碰巧一样的几个字节。 */
const JPEG = '\xff\xd8\xff\xe1\0\x10Exif\0\0MM' + '\xff\xe2\0\x10MPF\0MM' + '\xff\xe2\0\x10ICC_' + 'MMPF\0'
const SHOWN = JPEG.replace('\x10MPF\0', '\x10\0PF\0')

afterEach(() => {
  clearAvatars()
  closePreview()
  vi.clearAllMocks()
})

describe('服务器来的图片只显示主图', () => {
  it('JPEG 去掉附加图的标记，其余不变，原文件不动；别的格式原样返回', async () => {
    const file = blobOf(JPEG)
    const shown = await mainImage(file)
    expect([await read(shown), shown.type, await read(file)]).toEqual([SHOWN, 'image/jpeg', JPEG])
    for (const other of [blobOf('\x89PNG\xff\xe2\0\x10MPF\0', 'image/png'), blobOf('')]) expect(await mainImage(other)).toBe(other)
  })

  it('头像', async () => {
    h.avatar.mockResolvedValue(blobOf(JPEG))
    expect(avatarUrl(17, 3)).toBeUndefined()
    await vi.waitFor(() => expect(avatarUrl(17, 3)).toBeDefined())
    expect(await read(blobs.get(avatarUrl(17, 3)!))).toBe(SHOWN)
    expect(h.avatar).toHaveBeenCalledTimes(1)
  })

  it('文件预览；处理的途中关掉了，不再放进页面', async () => {
    const target = { file: { id: 6001, name: 'a.jpg', size: 10 } }
    h.preview.mockResolvedValue({ kind: 'image', status: 'ready' })
    h.content.mockResolvedValue(blobOf(JPEG))
    openPreview(target)
    await vi.waitFor(() => expect(state.value.at).toBe('image'))
    expect(await read(blobs.get((state.value as { url: string }).url))).toBe(SHOWN)
    closePreview()

    const file = blobOf(JPEG)
    const slice = vi.spyOn(file, 'slice').mockImplementation(() => (closePreview(), blobOf('\xff\xd8\xff')))
    h.content.mockResolvedValue(file)
    openPreview(target)
    await vi.waitFor(() => expect(slice).toHaveBeenCalled())
    await new Promise((resolve) => setTimeout(resolve, 20))
    expect([state.value.at, blobs.size]).toEqual(['loading', 0])
  })
})
