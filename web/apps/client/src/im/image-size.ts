/** 从图片文件头读宽高，不解码：画布很大的图片文件可以很小，直接放进 <img> 会占很多内存。 */

export interface ImageSize {
  width: number
  height: number
}

/** 表情的边长上限（stickers.md）。 */
export const STICKER_MAX_EDGE = 2048
/** 直连收到的图片：和服务端做缩略图的上限一样，约 6700 万像素。 */
export const LOCAL_MAX_PIXELS = 64 << 20

/** 先读这么多，JPEG 的宽高可能在后面，读不出来再读全部。 */
const HEAD = 64 * 1024

export async function readImageSize(blob: Blob): Promise<ImageSize | undefined> {
  const size = parseImageSize(new DataView(await blob.slice(0, HEAD).arrayBuffer()))
  return size ?? (blob.size > HEAD ? parseImageSize(new DataView(await blob.arrayBuffer())) : undefined)
}

/** PNG、JPG、GIF、WebP、BMP；不认识的、不完整的返回 undefined。 */
export function parseImageSize(v: DataView): ImageSize | undefined {
  try {
    const size = parse(v)
    return size && size.width > 0 && size.height > 0 ? size : undefined
  } catch {
    return undefined // 读到末尾还没有宽高
  }
}

function parse(v: DataView): ImageSize | undefined {
  const tag = (at: number) => String.fromCharCode(v.getUint8(at), v.getUint8(at + 1), v.getUint8(at + 2), v.getUint8(at + 3))
  if (v.getUint32(0) === 0x89504e47) return tag(12) === 'IHDR' ? { width: v.getUint32(16), height: v.getUint32(20) } : undefined
  if (v.getUint16(0) === 0xffd8) return jpeg(v)
  if (tag(0) === 'GIF8') return gif(v)
  if (tag(0) === 'RIFF' && tag(8) === 'WEBP') return webp(v, tag(12))
  if (v.getUint16(0) === 0x424d) {
    if (v.getUint32(14, true) === 12) return { width: v.getUint16(18, true), height: v.getUint16(20, true) }
    return { width: v.getInt32(18, true), height: Math.abs(v.getInt32(22, true)) } // 高是负数时从上往下存
  }
  return undefined
}

/** 逐段往后找第一个 SOF。 */
function jpeg(v: DataView): ImageSize | undefined {
  for (let at = 2; ; ) {
    if (v.getUint8(at) !== 0xff) return undefined
    const marker = v.getUint8(at + 1)
    if (marker === 0xff) at += 1 // 填充
    else if (marker === 0x01 || (marker >= 0xd0 && marker <= 0xd8)) at += 2 // 没有内容的段
    else if (marker >= 0xc0 && marker <= 0xcf && marker !== 0xc4 && marker !== 0xc8 && marker !== 0xcc) {
      return { height: v.getUint16(at + 5), width: v.getUint16(at + 7) }
    } else if (marker === 0xd9 || marker === 0xda) return undefined
    else at += 2 + v.getUint16(at + 2)
  }
}

/** 第一帧比画布大时，浏览器按第一帧撑大画布：取大的。 */
function gif(v: DataView): ImageSize {
  const size = { width: v.getUint16(6, true), height: v.getUint16(8, true) }
  const palette = (flags: number) => (flags & 0x80 ? 3 << ((flags & 7) + 1) : 0)
  for (let at = 13 + palette(v.getUint8(10)); ; ) {
    const block = v.getUint8(at)
    if (block === 0x2c) {
      return {
        width: Math.max(size.width, v.getUint16(at + 1, true) + v.getUint16(at + 5, true)),
        height: Math.max(size.height, v.getUint16(at + 3, true) + v.getUint16(at + 7, true)),
      }
    }
    if (block !== 0x21) return size
    // 扩展块：一串带长度的小段，长度 0 结束
    for (at += 2; v.getUint8(at); ) at += 1 + v.getUint8(at)
    at += 1
  }
}

function webp(v: DataView, chunk: string): ImageSize | undefined {
  const u24 = (at: number) => v.getUint16(at, true) | (v.getUint8(at + 2) << 16)
  if (chunk === 'VP8X') return { width: u24(24) + 1, height: u24(27) + 1 }
  if (chunk === 'VP8 ') return u24(23) === 0x2a019d ? { width: v.getUint16(26, true) & 0x3fff, height: v.getUint16(28, true) & 0x3fff } : undefined
  if (chunk !== 'VP8L' || v.getUint8(20) !== 0x2f) return undefined
  const bits = v.getUint32(21, true)
  return { width: (bits & 0x3fff) + 1, height: ((bits >>> 14) & 0x3fff) + 1 }
}
