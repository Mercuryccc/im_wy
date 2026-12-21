/**
 * 整文件 SHA-256 的 Web Worker（file-hash.ts 的 workerHasher 创建）。
 *
 * 主线程把 File / Blob 传进来（结构化克隆只传引用，不复制内容），这里按 4 MB 逐段读、逐段喂给流式哈希，
 * 内存占用不随文件大小增长。进度每读完一段报一次；主线程要取消就直接 terminate。
 */
import { Sha256 } from './sha256'

/** 主线程 → Worker。 */
export interface HashRequest {
  blob: Blob
  slice: number
}

/** Worker → 主线程。 */
export type HashReply = { type: 'progress'; done: number } | { type: 'done'; sha256: string } | { type: 'error'; message: string }

// tsconfig 的 lib 是 DOM（不含 WebWorker），这里只声明用到的两个成员
const ctx = self as unknown as {
  onmessage: ((e: MessageEvent<HashRequest>) => void) | null
  postMessage(msg: HashReply): void
}

ctx.onmessage = (e) => {
  void run(e.data)
}

async function run({ blob, slice }: HashRequest): Promise<void> {
  try {
    const hash = new Sha256()
    for (let pos = 0; pos < blob.size; pos += slice) {
      const end = Math.min(pos + slice, blob.size)
      hash.update(new Uint8Array(await blob.slice(pos, end).arrayBuffer()))
      ctx.postMessage({ type: 'progress', done: end })
    }
    ctx.postMessage({ type: 'done', sha256: hash.hex() })
  } catch (err) {
    ctx.postMessage({ type: 'error', message: err instanceof Error ? err.message : String(err) })
  }
}
