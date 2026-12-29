/** 头像图片：需要 Authorization 头，不能直接写进 <img src>（org.md），取回后转成 blob: 地址；按 id:版本缓存。 */
import { reactive } from 'vue'
import { im } from '../client'
import { mainImage } from './image-bytes'

const urls = reactive(new Map<string, string>())
const failed = new Set<string>()

export function avatarUrl(id: number, version: number | undefined): string | undefined {
  if (!version) return undefined
  const key = `${id}:${version}`
  const hit = urls.get(key)
  if (hit) return hit
  if (!failed.has(key)) {
    failed.add(key) // 失败（没有头像、看不到）后不再重试，直到换版本
    im.org
      .avatar(id, version)
      .then(mainImage)
      .then((blob) => {
        urls.set(key, URL.createObjectURL(blob))
        failed.delete(key)
      })
      .catch(() => {})
  }
  return undefined
}

/** 登出时释放 blob 地址。 */
export function clearAvatars(): void {
  for (const url of urls.values()) URL.revokeObjectURL(url)
  urls.clear()
  failed.clear()
}

/** 上传的头像：正方形 256 × 256 像素，不超过 512 KB（org.md「PUT /api/v1/org/me/avatar」）。 */
export const AVATAR_SIZE = 256
export const AVATAR_MAX_BYTES = 512 * 1024

/** 图片读不出来（不是图片、文件坏了）。 */
export class AvatarImageError extends Error {}

function canvasBlob(canvas: HTMLCanvasElement, type: string, quality?: number): Promise<Blob> {
  return new Promise((resolve, reject) => canvas.toBlob((b) => (b ? resolve(b) : reject(new AvatarImageError('图片转换失败'))), type, quality))
}

/**
 * 把选的图片做成头像：居中裁成正方形，缩放到 256 × 256。
 * PNG 原图出 PNG（保留透明）；其他格式出 JPEG（透明处垫白底）；PNG 超过 512 KB 时改出 JPEG。
 * 裁哪一块不能手动调整（原型只有“更换头像”按钮，待确认）。
 */
export async function cropAvatar(file: Blob): Promise<Blob> {
  let bitmap: ImageBitmap
  try {
    bitmap = await createImageBitmap(file)
  } catch {
    throw new AvatarImageError('读不出这张图片，换一张试试')
  }
  try {
    const side = Math.min(bitmap.width, bitmap.height)
    if (side < 1) throw new AvatarImageError('读不出这张图片，换一张试试')
    const canvas = document.createElement('canvas')
    canvas.width = AVATAR_SIZE
    canvas.height = AVATAR_SIZE
    const ctx = canvas.getContext('2d')
    if (!ctx) throw new AvatarImageError('图片转换失败')
    ctx.imageSmoothingQuality = 'high'
    const draw = (opaque: boolean): void => {
      ctx.clearRect(0, 0, AVATAR_SIZE, AVATAR_SIZE)
      if (opaque) {
        ctx.fillStyle = '#fff'
        ctx.fillRect(0, 0, AVATAR_SIZE, AVATAR_SIZE)
      }
      ctx.drawImage(bitmap, (bitmap.width - side) / 2, (bitmap.height - side) / 2, side, side, 0, 0, AVATAR_SIZE, AVATAR_SIZE)
    }
    if (file.type === 'image/png') {
      draw(false)
      const png = await canvasBlob(canvas, 'image/png')
      if (png.size <= AVATAR_MAX_BYTES) return png
    }
    draw(true)
    return await canvasBlob(canvas, 'image/jpeg', 0.9)
  } finally {
    bitmap.close()
  }
}
