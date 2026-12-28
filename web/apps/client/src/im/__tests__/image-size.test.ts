// @vitest-environment node
import { describe, expect, it, vi } from 'vitest'

vi.mock('../../client', () => ({ im: {} }))
const { parseImageSize, readImageSize } = await import('../image-size')
const { clearImages, imageEntry, imageFetchers, loadImage, localImageId, localImages, localTooLarge, stickerTooLarge } = await import('../images')

const bytes = (...parts: Array<string | number[]>) => new Uint8Array(parts.flatMap((p) => (typeof p === 'string' ? [...p].map((c) => c.charCodeAt(0)) : p)))
const be = (n: number, len = 4) => Array.from({ length: len }, (_, i) => (n >>> (8 * (len - 1 - i))) & 255)
const le = (n: number, len = 2) => be(n, len).reverse()
const png = (w: number, h: number) => bytes([0x89], 'PNG\r\n', [0x1a, 0x0a], be(13), 'IHDR', be(w), be(h), [8, 6, 0, 0, 0])
const jpg = (w: number, h: number, exif = 10) => bytes([0xff, 0xd8, 0xff, 0xe1], be(exif + 2, 2), Array(exif).fill(0) as number[], [0xff, 0xff, 0xdb], be(4, 2), [0, 0, 0xff, 0xc2, 0, 17, 8], be(h, 2), be(w, 2), [3])
const gif = (w: number, h: number, fw = w, fh = h, palette = 0x81) =>
  bytes('GIF89a', le(w), le(h), [palette, 0, 0], Array(palette & 0x80 ? 12 : 0).fill(9) as number[], [0x21, 0xf9, 4, 0, 0, 0, 0, 0, 0x21, 0xfe, 2, 65, 66, 1, 67, 0, 0x2c], le(0), le(0), le(fw), le(fh), [0])
const webp = (chunk: string, data: number[]) => bytes('RIFF', le(99, 4), 'WEBP', chunk, le(data.length, 4), data)
const parse = (b: Uint8Array) => parseImageSize(new DataView(b.buffer))
const blob = (b: Uint8Array) => new Blob([b as Uint8Array<ArrayBuffer>])

describe('从文件头读宽高', () => {
  it('PNG、JPG、GIF、WebP、BMP', () => {
    const size = { width: 8000, height: 6000 }
    const files = [
      png(8000, 6000), jpg(8000, 6000), gif(8000, 6000), gif(8000, 6000, 1, 1, 0),
      webp('VP8X', [0, 0, 0, 0, ...le(7999, 3), ...le(5999, 3)]),
      webp('VP8 ', [0, 0, 0, 0x9d, 1, 0x2a, ...le(8000), ...le(6000)]),
      webp('VP8L', [0x2f, ...le(7999 | (5999 << 14), 4)]),
      bytes('BM', Array(12).fill(0) as number[], le(40, 4), le(8000, 4), le(-6000, 4)),
      bytes('BM', Array(12).fill(0) as number[], le(12, 4), le(8000), le(6000)),
    ]
    expect(files.map(parse)).toEqual(files.map(() => size))
  })

  it('GIF 的第一帧比画布大：按第一帧算', () => {
    expect(parse(gif(10, 10, 8000, 20))).toEqual({ width: 8000, height: 20 })
  })

  it('不认识的、不完整的、宽高是 0 的读不出来', () => {
    for (const b of [bytes(''), bytes('hello world, hello'), png(8, 8).slice(0, 20), jpg(8, 8).slice(0, 12), gif(8, 8).slice(0, 14), png(0, 8), bytes([0, 0, 1, 0, 1, 0])]) expect(parse(b)).toBeUndefined()
  })

  it('JPG 的宽高在很后面也读得到', async () => {
    const parts = Array.from({ length: 3 }, () => [0xff, 0xe2, ...be(60_002, 2), ...(Array(60_000).fill(0) as number[])]).flat()
    expect(await readImageSize(blob(bytes([0xff, 0xd8], parts, [...jpg(8000, 6000).slice(2)])))).toEqual({ width: 8000, height: 6000 })
  })
})

describe('取回的图片太大', () => {
  const load = async (kind: 'thumb' | 'original', id: number) => {
    loadImage(kind, id)
    await vi.waitFor(() => expect(imageEntry(kind, id)?.status).toBe('ready'))
    return imageEntry(kind, id)!
  }

  it('表情：边长超过 2048、读不出宽高的算太大，缩略图不查', async () => {
    const files = [png(2048, 2048), png(2049, 1), gif(10, 8000), bytes('????')]
    imageFetchers.original = imageFetchers.thumb = async (id) => blob(files[id - 1]!)
    expect(await Promise.all(files.map(async (_, i) => stickerTooLarge(await load('original', i + 1))))).toEqual([false, true, true, true])
    expect(localTooLarge(2, await load('thumb', 2))).toBe(false)
    clearImages()
  })

  it('直连收到的图片：超过约 6700 万像素、读不出宽高的算太大', async () => {
    const files: Record<string, Uint8Array> = { a: png(8192, 8192), b: png(8193, 8192), c: bytes('????') }
    localImages.read = async (path) => blob(files[path]!)
    const large = async (path: string) => localTooLarge(localImageId(path), await load('thumb', localImageId(path)))
    expect([await large('a'), await large('b'), await large('c')]).toEqual([false, true, true])
    clearImages()
  })
})
