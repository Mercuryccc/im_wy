/** 头像图片：需要 Authorization 头，不能直接写进 <img src>（org.md），取回后转成 blob: 地址；按 id:版本缓存。 */
import { reactive } from 'vue'
import { im } from '../client'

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
