/**
 * 后台下载文件用的 fetch：连接层的 REST 封装把响应当 JSON 读，只有 GET 能取二进制，还拿不到文件名；
 * 后台的导出（POST）和下载都要文件内容和 Content-Disposition 里的文件名。
 * 做法：下载时把请求的 signal 登记在这里，成功的响应在这里取走内容；失败的照原样交给连接层转成 ApiError。
 */
import type { FetchLike } from '@im/core'

export interface FileResult {
  blob: Blob
  name: string
}

const waiting = new WeakMap<AbortSignal, (file: FileResult) => void>()

/** 登记一次下载：用返回的 signal 发请求，成功后 take 收到文件。 */
export function expectFile(take: (file: FileResult) => void): AbortSignal {
  const { signal } = new AbortController()
  waiting.set(signal, take)
  return signal
}

export const adminFetch: FetchLike = async (input, init) => {
  const res = await fetch(input, init)
  const take = init?.signal ? waiting.get(init.signal) : undefined
  if (!take || !res.ok) return res
  take({ blob: await res.blob(), name: fileName(res.headers.get('Content-Disposition') ?? '') })
  return new Response(null, { status: 204 })
}

/** 取文件名：优先 filename*（UTF-8 百分号编码），没有再用 filename。 */
export function fileName(disposition: string): string {
  const star = /filename\*=(?:UTF-8'')?([^;]+)/i.exec(disposition)?.[1]
  if (star) {
    try {
      return decodeURIComponent(star.trim().replace(/^"|"$/g, ''))
    } catch {
      // 编码不对就用 filename
    }
  }
  return /filename="?([^";]+)"?/i.exec(disposition)?.[1] ?? '下载'
}
