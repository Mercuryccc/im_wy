import { afterEach, describe, expect, it, vi } from 'vitest'

vi.mock('../../client', () => ({ im: {} }))
const { clearImages, imageEntry, imageFetchers, loadImage, localImageId, localImages, localTooLarge, stickerTooLarge } = await import('../images')

const { measure } = imageFetchers
let made = 0
const revoked = vi.fn()
URL.createObjectURL = () => `blob:${++made}`
URL.revokeObjectURL = revoked

afterEach(() => {
  clearImages()
  imageFetchers.measure = measure
  vi.unstubAllGlobals()
  vi.clearAllMocks()
})

const load = async (kind: 'thumb' | 'original', id: number) => {
  loadImage(kind, id)
  await vi.waitFor(() => expect(imageEntry(kind, id)?.status).toBe('ready'))
  return imageEntry(kind, id)!
}

describe('取回的图片太大', () => {
  it('表情：边长超过 2048、读不出宽高的算太大；缩略图不查', async () => {
    const sizes = [[2048, 2048], [2049, 1], [10, 8000], undefined]
    imageFetchers.original = imageFetchers.thumb = async () => new Blob(['x'])
    const seen = vi.fn()
    let n = 0
    imageFetchers.measure = async (url) => {
      seen(url)
      const [width, height] = sizes[n++] ?? []
      return width && height ? { width, height } : undefined
    }
    const got = []
    for (const id of [1, 2, 3, 4]) got.push(await load('original', id))
    expect(got.map(stickerTooLarge)).toEqual([false, true, true, true])
    expect(seen.mock.calls.flat()).toEqual(got.map((e) => e.url)) // 量的和显示的是同一个地址
    expect(localTooLarge(2, await load('thumb', 2))).toBe(false)
    expect(seen).toHaveBeenCalledTimes(4)
  })

  it('直连收到的图片：超过约 6700 万像素、读不出宽高的算太大', async () => {
    const sizes: Record<string, number | undefined> = { a: 8192, b: 8193, c: undefined }
    localImages.read = async (path) => new Blob([path])
    const large = async (path: string) => {
      imageFetchers.measure = async () => (sizes[path] ? { width: sizes[path], height: 8192 } : undefined)
      return localTooLarge(localImageId(path), await load('thumb', localImageId(path)))
    }
    expect([await large('a'), await large('b'), await large('c')]).toEqual([false, true, true])
  })

  it('宽高由浏览器来读，Image 不放进页面；打不开的读不出来', async () => {
    const made: Array<{ onload?: () => void; onerror?: () => void; src?: string; naturalWidth: number; naturalHeight: number }> = []
    vi.stubGlobal('Image', class { naturalWidth = 0; naturalHeight = 0; constructor() { made.push(this) } })
    const [good, bad] = [measure('blob:a'), measure('blob:b')]
    Object.assign(made[0]!, { naturalWidth: 8000, naturalHeight: 6000 }).onload!()
    made[1]!.onerror!()
    expect([await good, await bad, made[0]!.src]).toEqual([{ width: 8000, height: 6000 }, undefined, 'blob:a'])
  })

  it('量到一半退出登录：地址释放掉，不进缓存', async () => {
    imageFetchers.original = async () => new Blob(['x'])
    let done: ((size: undefined) => void) | undefined
    imageFetchers.measure = () => new Promise((resolve) => (done = resolve))
    loadImage('original', 9)
    await vi.waitFor(() => expect(done).toBeDefined())
    clearImages()
    done!(undefined)
    await vi.waitFor(() => expect(revoked).toHaveBeenCalledWith(`blob:${made}`))
    expect(imageEntry('original', 9)).toBeUndefined()
  })
})
