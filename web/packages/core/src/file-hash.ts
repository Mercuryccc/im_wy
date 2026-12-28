/**
 * 上传前的哈希计算（docs/api/http/files.md「上传流程」第 2 步、秒传应答、分块校验）。
 *
 * - 整文件 SHA-256：浏览器端在 Web Worker 里流式计算（hash-worker.ts）；没有 Worker 的环境（单测、
 *   个别老浏览器）退回主线程分段计算，每段之间让出事件循环。桌面端由 Rust 计算，在
 *   「截图、标注与桌面端文件集成」里换成桌面端的 FileHasher，这里只定接口。
 * - 分块（8 MB）的 SHA-256：优先 crypto.subtle（原生）；不在安全上下文（http 访问）时没有
 *   crypto.subtle，退回 sha256.ts。
 */
import { plainName } from './file-name'
import { Sha256, sha256Hex, toHex } from './sha256'

/** 每次读入的长度：内存占用与进度粒度的折中。 */
export const HASH_READ_SLICE = 4 * 1024 * 1024

/**
 * 待上传的文件。浏览器端由 File / Blob 包一层（blobSource）；
 * 桌面端按本机路径实现（桌面端重启后继续上传时，用路径重新打开文件）。
 */
export interface UploadSource {
  name: string
  size: number
  /** 文件的修改时间（毫秒），用来判断同一个文件；没有时为 undefined。 */
  lastModified?: number
  /** 浏览器给的 MIME 类型，只作参考（服务端按扩展名确定 MIME）。 */
  type?: string
  /** 读 [start, end) 字节。 */
  slice(start: number, end: number): Promise<ArrayBuffer>
  /** 浏览器端的原始 Blob：交给 Worker 计算哈希、解码图片尺寸。 */
  blob?: Blob
  /** 桌面端：本机文件路径。有路径的上传写进记录，客户端重启后按路径重新打开、接着传。 */
  path?: string
}

export function blobSource(blob: Blob, name?: string): UploadSource {
  const file = blob as Partial<File>
  return {
    name: plainName(name ?? file.name ?? 'file'),
    size: blob.size,
    lastModified: file.lastModified,
    type: blob.type || undefined,
    slice: (start, end) => blob.slice(start, end).arrayBuffer(),
    blob,
  }
}

export interface HashOptions {
  /** 已读字节数、总字节数。 */
  onProgress?: (done: number, total: number) => void
  signal?: AbortSignal
}

/** 计算整个文件的 SHA-256（64 位小写十六进制）。 */
export type FileHasher = (source: UploadSource, opts?: HashOptions) => Promise<string>

function abortError(): DOMException {
  return new DOMException('已取消', 'AbortError')
}

/** 主线程分段计算：没有 Worker 时用；每段之间让出事件循环，界面不卡死。 */
export const hashInThread: FileHasher = async (source, opts = {}) => {
  const hash = new Sha256()
  for (let pos = 0; pos < source.size; pos += HASH_READ_SLICE) {
    if (opts.signal?.aborted) throw abortError()
    const end = Math.min(pos + HASH_READ_SLICE, source.size)
    hash.update(new Uint8Array(await source.slice(pos, end)))
    opts.onProgress?.(end, source.size)
    await new Promise((r) => setTimeout(r, 0))
  }
  if (opts.signal?.aborted) throw abortError()
  return hash.hex()
}

/** Worker 计算：每个文件起一个 Worker，算完或取消即结束；脚本加载不到（服务器升级过、页面还是旧的）时退回主线程。 */
export const hashInWorker: FileHasher = (source, opts = {}) => {
  const blob = source.blob
  if (!blob) return hashInThread(source, opts)
  return new Promise<string>((resolve, reject) => {
    if (opts.signal?.aborted) {
      reject(abortError())
      return
    }
    let worker: Worker
    try {
      worker = new Worker(new URL('./hash-worker.ts', import.meta.url), { type: 'module' })
    } catch {
      // 起不来（例如内容安全策略不允许）：退回主线程
      hashInThread(source, opts).then(resolve, reject)
      return
    }
    let started = false
    const done = (): void => {
      worker.terminate()
      opts.signal?.removeEventListener('abort', onAbort)
    }
    const onAbort = (): void => {
      done()
      reject(abortError())
    }
    opts.signal?.addEventListener('abort', onAbort)
    worker.onmessage = (e: MessageEvent<{ type: string; done?: number; sha256?: string; message?: string }>) => {
      const m = e.data
      started = true
      if (m.type === 'progress') opts.onProgress?.(m.done ?? 0, source.size)
      else if (m.type === 'done') {
        done()
        resolve(m.sha256 ?? '')
      } else {
        // Worker 里只有读文件会失败；浏览器给的是英文原因，按读文件失败处理，界面显示中文（uploadErrorText）
        done()
        reject(new DOMException(m.message || '读取文件失败', 'NotReadableError'))
      }
    }
    worker.onerror = () => {
      done()
      // 一条消息都没有收到过：脚本没有加载到
      if (!started) hashInThread(source, opts).then(resolve, reject)
      else reject(new Error('计算校验值失败，请重新发送'))
    }
    worker.postMessage({ blob, slice: HASH_READ_SLICE })
  })
}

/** 当前环境默认的整文件哈希：有 Worker 用 Worker，否则主线程。 */
export function defaultFileHasher(): FileHasher {
  return typeof Worker === 'undefined' ? hashInThread : hashInWorker
}

/** 一段内存数据的 SHA-256：分块校验、秒传应答用。 */
export async function sha256Of(...parts: Uint8Array[]): Promise<string> {
  const subtle = globalThis.crypto?.subtle
  if (subtle) {
    let data: Uint8Array
    if (parts.length === 1) data = parts[0]!
    else {
      data = new Uint8Array(parts.reduce((n, p) => n + p.length, 0))
      let off = 0
      for (const p of parts) {
        data.set(p, off)
        off += p.length
      }
    }
    try {
      return toHex(new Uint8Array(await subtle.digest('SHA-256', data as Uint8Array<ArrayBuffer>)))
    } catch {
      // 少数环境 subtle 存在但不可用：退回纯 TS
    }
  }
  return sha256Hex(...parts)
}
