/**
 * 单测用的文件服务（内存实现）：按 docs/api/http/files.md 和接口桩的行为模拟创建上传、秒传挑战、
 * 分块校验、续传位图、完成时整文件校验。只在单测里使用，不进生产包。
 */
import type { FileInfo, FilePolicyResponse, UploadCreateRequest, UploadSession } from '@im/protocol'
import type { FileApi } from './file-api'
import type { UploadSource } from './file-hash'
import { sha256Hex } from './sha256'
import { encodeBitmap } from './upload'
import { ApiError } from './rest'

interface Session {
  id: string
  req: UploadCreateRequest
  status: 'challenge' | 'uploading' | 'completed'
  chunks: Array<Uint8Array | undefined>
  challenge?: { offset: number; length: number; nonce: string }
  file?: FileInfo
}

export class FakeFileServer {
  chunkSize = 1024
  parallel = 3
  policyValue: FilePolicyResponse = { max_file_size: 4294967296, type_rule: 'blacklist', extensions: [], chunk_size: 1024, upload_parallel: 3 }
  /** 已入库的内容（sha256 → 字节）。 */
  readonly blobs = new Map<string, Uint8Array>()
  readonly sessions = new Map<string, Session>()
  readonly calls: string[] = []
  /** 每次分块请求前调用；返回错误就抛出（模拟断网、频率限制等）。 */
  chunkFault?: (index: number, attempt: number) => unknown
  /** 完成前调用；返回错误就抛出。 */
  completeFault?: () => unknown
  /** 强制秒传应答判错。 */
  rejectProof = false
  private seq = 0
  private fileSeq = 100000
  private attempts = new Map<number, number>()

  private find(id: string): Session {
    const s = this.sessions.get(id)
    if (!s) throw new ApiError(404, 'not_found', '上传会话不存在')
    return s
  }

  private view(s: Session): UploadSession {
    const count = Math.ceil(s.req.size / this.chunkSize)
    const bits = Array.from({ length: count }, (_, i) => !!s.chunks[i])
    return {
      upload_id: s.id,
      status: s.status,
      name: s.req.name,
      size: s.req.size,
      sha256: s.req.sha256,
      purpose: s.req.purpose,
      conv_id: s.req.conv_id,
      chunk_size: this.chunkSize,
      chunk_count: count,
      received: encodeBitmap(bits),
      received_count: bits.filter(Boolean).length,
      parallel: this.parallel,
      challenge: s.status === 'challenge' ? s.challenge : undefined,
      file: s.file,
      created_at: '2027-01-11T01:20:00.000Z',
      expires_at: '2027-01-18T01:20:00.000Z',
    }
  }

  private makeFile(s: Session): FileInfo {
    return {
      id: ++this.fileSeq,
      name: s.req.name,
      size: s.req.size,
      mime: 'application/octet-stream',
      sha256: s.req.sha256,
      purpose: s.req.purpose,
      conv_id: s.req.conv_id,
      uploader_kind: 'user',
      uploader_id: 9,
      created_at: '2027-01-11T01:27:40.512Z',
      thumb_status: 'none',
      preview: { kind: 'none', status: 'unsupported', reason: 'type_unsupported' },
    } as FileInfo
  }

  readonly api: FileApi = {
    policy: async () => {
      this.calls.push('policy')
      return this.policyValue
    },
    createUpload: async (req: UploadCreateRequest) => {
      this.calls.push('create')
      for (const s of this.sessions.values()) {
        if (s.status !== 'completed' && s.req.sha256 === req.sha256 && s.req.size === req.size && s.req.conv_id === req.conv_id) {
          s.req = { ...s.req, name: req.name }
          return this.view(s)
        }
      }
      const id = `up_${++this.seq}`
      const s: Session = { id, req, status: 'uploading', chunks: [] }
      const have = this.blobs.get(req.sha256)
      if (have && have.length === req.size) {
        const length = Math.min(req.size, 1024 * 1024)
        s.status = 'challenge'
        s.challenge = { offset: Math.max(0, req.size - length), length, nonce: btoa('nonce-' + id) }
      }
      this.sessions.set(id, s)
      return this.view(s)
    },
    getUpload: async (id: string) => {
      this.calls.push('get')
      return this.view(this.find(id))
    },
    proof: async (id: string, sha256: string) => {
      this.calls.push('proof')
      const s = this.find(id)
      if (s.status !== 'challenge' || !s.challenge) throw new ApiError(409, 'conflict', '状态不对', { status: s.status })
      const data = this.blobs.get(s.req.sha256)!
      const nonce = Uint8Array.from(atob(s.challenge.nonce), (c) => c.charCodeAt(0))
      const want = sha256Hex(nonce, data.subarray(s.challenge.offset, s.challenge.offset + s.challenge.length))
      if (this.rejectProof || want !== sha256) {
        s.status = 'uploading'
        s.challenge = undefined
        throw new ApiError(400, 'upload_proof_failed', '秒传应答不对')
      }
      s.status = 'completed'
      s.file = this.makeFile(s)
      return this.view(s)
    },
    putChunk: async (id: string, index: number, body: ArrayBuffer, sha256: string) => {
      this.calls.push(`chunk:${index}`)
      const attempt = (this.attempts.get(index) ?? 0) + 1
      this.attempts.set(index, attempt)
      const fault = this.chunkFault?.(index, attempt)
      if (fault) throw fault
      const s = this.find(id)
      if (s.status === 'completed') throw new ApiError(409, 'conflict', '已完成', { status: s.status })
      const data = new Uint8Array(body)
      if (sha256Hex(data) !== sha256) throw new ApiError(400, 'chunk_hash_mismatch', '分块校验不一致')
      if (s.status === 'challenge') {
        s.status = 'uploading'
        s.challenge = undefined
      }
      if (!s.chunks[index]) s.chunks[index] = data
      const v = this.view(s)
      return { index, received_count: v.received_count, chunk_count: v.chunk_count }
    },
    complete: async (id: string) => {
      this.calls.push('complete')
      const fault = this.completeFault?.()
      if (fault) throw fault
      const s = this.find(id)
      if (s.status === 'completed') return this.view(s)
      const count = Math.ceil(s.req.size / this.chunkSize)
      const missing = Array.from({ length: count }, (_, i) => i).filter((i) => !s.chunks[i]).length
      if (missing > 0) throw new ApiError(409, 'upload_incomplete', '还有块没收到', { missing_count: missing })
      const all = new Uint8Array(s.req.size)
      s.chunks.forEach((c, i) => all.set(c!, i * this.chunkSize))
      if (sha256Hex(all) !== s.req.sha256) {
        this.sessions.delete(id)
        throw new ApiError(422, 'file_hash_mismatch', '整文件校验不一致')
      }
      this.blobs.set(s.req.sha256, all)
      s.status = 'completed'
      s.file = this.makeFile(s)
      return this.view(s)
    },
    cancelUpload: async (id: string) => {
      this.calls.push('cancel')
      this.sessions.delete(id)
    },
  } as unknown as FileApi

  /** 第 index 块被尝试上传的次数。 */
  attemptsOf(index: number): number {
    return this.attempts.get(index) ?? 0
  }

  chunkCalls(): number {
    return this.calls.filter((c) => c.startsWith('chunk:')).length
  }
}

/** 确定的伪随机字节（单测用）。 */
export function testBytes(size: number, seed = 1): Uint8Array {
  const out = new Uint8Array(size)
  let x = seed >>> 0 || 1
  for (let i = 0; i < size; i++) {
    x ^= x << 13
    x ^= x >>> 17
    x ^= x << 5
    out[i] = x & 0xff
  }
  return out
}

/** 内存里的待上传文件（单测不依赖运行环境的 Blob 实现）。blob 字段只当作“同一个文件”的标识。 */
export function memorySource(bytes: Uint8Array, name = '数据库备份.tar.gz'): UploadSource {
  return {
    name,
    size: bytes.length,
    lastModified: 1,
    slice: async (start, end) => bytes.slice(start, end).buffer,
    blob: {} as Blob,
  }
}
