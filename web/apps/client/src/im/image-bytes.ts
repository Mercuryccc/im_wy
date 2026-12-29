/** 服务器来的图片放进页面之前的处理：JPEG 里附加的图（例如 HDR 增益图）不要，只显示主图。 */

export const JPEG = [0xff, 0xd8, 0xff]
/** 写着附加的图在文件里什么位置，在 APP2 段的开头：前面是 ff e2 和两个字节的长度。 */
const MPF = [0x4d, 0x50, 0x46, 0]
const APP2 = [0xff, 0xe2]
export const matchAt = (bytes: Uint8Array, want: number[], at = 0): boolean => want.every((b, k) => bytes[at + k] === b)

/** 把标记的第一个字节改成 0，浏览器就不认了；长度不变。segment 是这个标记所在的段，在它前面 4 个字节。 */
export function blank(bytes: Uint8Array, mark: number[], segment: number[] = []): void {
  for (let i = bytes.indexOf(mark[0]!); i >= 0; i = bytes.indexOf(mark[0]!, i + 1)) if (matchAt(bytes, mark, i) && matchAt(bytes, segment, i - 4)) bytes[i] = 0
}

/**
 * 显示用的图片：浏览器会把附加的图按它自己的大小一起解出来，看主图的宽高看不出。
 * JPEG 换成去掉了那个标记的副本，长度不变；别的格式原样返回。下载、转发的仍用原文件。
 */
export async function mainImage(blob: Blob): Promise<Blob> {
  if (!matchAt(new Uint8Array(await blob.slice(0, JPEG.length).arrayBuffer()), JPEG)) return blob
  const bytes = new Uint8Array(await blob.arrayBuffer())
  blank(bytes, MPF, APP2) // 画面数据里碰巧一样的不能动，所以前面的 APP2 也要对上
  return new Blob([bytes], { type: 'image/jpeg' })
}
