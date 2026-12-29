// @vitest-environment node
// jsdom 的 Blob 读不出内容，认不了格式
import { afterEach, describe, expect, it, vi } from 'vitest'

vi.mock('../../client', () => ({ im: {} }))
const { clearImages, imageEntry, imageFetchers, loadImage, localImageId, localImages, localTooLarge, stickerTooLarge } = await import('../images')

const { measure } = imageFetchers
let made = 0
const blobs = new Map<string, Blob>()
const revoked = vi.fn()
URL.createObjectURL = (blob) => (blobs.set(`blob:${++made}`, blob as Blob), `blob:${made}`)
const GIF = 'GIF89a'
const bytes = (s: string) => Uint8Array.from(s, (c) => c.charCodeAt(0))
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
    imageFetchers.original = imageFetchers.thumb = async () => new Blob([GIF])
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
    localImages.read = async (path) => new Blob([GIF, path])
    const large = async (path: string) => {
      imageFetchers.measure = async () => (sizes[path] ? { width: sizes[path], height: 8192 } : undefined)
      return localTooLarge(localImageId(path), await load('thumb', localImageId(path)))
    }
    expect([await large('a'), await large('b'), await large('c')]).toEqual([false, true, true])
  })

  it('JPEG：显示的不带附加的图、留着 EXIF；量的两样都去掉，量完就释放；原文件不动', async () => {
    const mpf = '\xff\xe2\0\x10MPF\0MM'
    const jpeg = '\xff\xd8\xff\xe1\0\x10Exif\0\0MM' + mpf + '\xff\xff\xe2\0\x10MPF\0II' + '\xff\xe1\0\x10Exif\0\xffMM' + 'EExif\0Z' + 'MPF\0' + 'Exif 不是标记'.slice(0, 5)
    const file = new Blob([bytes(jpeg)])
    imageFetchers.original = async () => file
    let measured = ''
    imageFetchers.measure = async (url) => ((measured = url), { width: 8000, height: 8000 })
    const entry = await load('original', 5)
    const read = async (blob: Blob) => String.fromCharCode(...new Uint8Array(await blob.arrayBuffer()))
    const shown = jpeg.replaceAll('\x10MPF\0', '\x10\0PF\0')
    expect(await read(blobs.get(entry.url!)!)).toBe(shown)
    expect(await read(blobs.get(measured)!)).toBe(shown.replaceAll('Exif\0', '\0xif\0'))
    expect([await read(file), measured === entry.url, revoked.mock.calls]).toEqual([jpeg, false, [[measured]]])
    expect(stickerTooLarge(entry)).toBe(true)
  })

  it('认得的格式才量；别的（例如 AVIF）、空文件算读不出', async () => {
    imageFetchers.measure = vi.fn(async () => ({ width: 240, height: 240 }))
    const heads = ['\x89PNG\r\n\x1a\n', 'GIF87a', 'GIF89a', 'RIFF\n\r\0\0WEBPVP8 ', 'BM', '\xff\xd8\xff\xe0', '\0\0\0 ftypavif', 'RIFF\0\0\0\0WAVE', '']
    const got = []
    for (const [i, head] of heads.entries()) {
      imageFetchers.original = async () => new Blob([bytes(head)])
      got.push(!(await load('original', 20 + i)).size)
    }
    expect(got).toEqual([false, false, false, false, false, false, true, true, true])
    expect(imageFetchers.measure).toHaveBeenCalledTimes(6)
  })

  it('不是 JPEG 的，显示的就是原文件；宽高读到一半出错算读不出', async () => {
    const file = new Blob([bytes(GIF + '\xff\xe2\0\x10MPF\0')])
    imageFetchers.original = async () => file
    imageFetchers.measure = () => Promise.reject(new Error('出错'))
    const entry = await load('original', 6)
    expect([blobs.get(entry.url!) === file, entry.size]).toEqual([true, undefined])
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
    imageFetchers.original = async () => new Blob([GIF])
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
