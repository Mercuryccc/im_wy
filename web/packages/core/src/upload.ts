/**
 * 上传引擎（docs/api/http/files.md「上传流程」）：预检 → 整文件哈希 → 创建上传 →（秒传应答）→
 * 8 MB 分块、按建议并发上传 → 完成。
 *
 * - 断点续传：取回位图只传缺的块。暂停就是不再发新块（正在发的块中止，下次重传这一块）；
 *   网络中断时分块按 1、2、4 秒退避重试，仍失败就停在“网络中断”，连接恢复（networkRestored）或手动继续时接着传。
 * - 秒传：服务器已有相同内容时按挑战回答 SHA-256(nonce ‖ 区间字节)；答错按普通上传处理。
 * - 同时进行的任务默认 2 个（服务端限制每人同时 6 个分块请求，够两个文件各 3 路）；其余排队。
 * - 浏览器端不把上传状态写进本地存储：刷新页面后重新选同一个文件，服务端按相同参数取回原会话，只传缺的块。
 *   桌面端重启后继续上传用 UploadJournal：本引擎在关键时刻写记录，桌面端启动时用 restore 恢复（由
 *   「截图、标注与桌面端文件集成」实现记录的存取和按路径重新打开文件）。
 */
import {
  CodeConflict,
  CodeFileChunkHashMismatch,
  CodeFileHashMismatch,
  CodeFileTooLarge,
  CodeFileTypeNotAllowed,
  CodeFileUploadExpired,
  CodeFileUploadIncomplete,
  CodeFileUploadProofFailed,
  CodeForbidden,
  CodeNotFound,
  CodeNotMember,
  CodeRateLimited,
  type FileInfo,
  type FilePolicyResponse,
  type UploadCreateRequest,
  type UploadSession,
} from '@im/protocol'
import type { FileApi } from './file-api'
import { defaultFileHasher, sha256Of, type FileHasher, type UploadSource } from './file-hash'
import { formatFileSize } from './present'
import { ApiError } from './rest'

export type UploadPurpose = 'chat' | 'space' | 'notice' | 'sticker'

/** 上传的用途和目标（files.md「用途」）。 */
export interface UploadTarget {
  purpose: UploadPurpose
  conv_id?: number
  space_id?: number
  parent_id?: number | null
}

/**
 * 任务阶段：
 * queued 排队；hashing 计算校验值；uploading 上传分块（含秒传应答）；completing 服务端整文件校验；
 * paused 手动暂停；interrupted 网络中断后停下；done 完成；failed 失败；canceled 已取消。
 */
export type UploadPhase = 'queued' | 'hashing' | 'uploading' | 'completing' | 'paused' | 'interrupted' | 'done' | 'failed' | 'canceled'

export interface UploadSnapshot {
  /** 本机任务 ID。 */
  id: string
  name: string
  size: number
  target: UploadTarget
  phase: UploadPhase
  /** 已算完校验值的字节数。 */
  hashed: number
  /** 服务端已收到的字节数。 */
  sent: number
  /** 最近几秒的上传速度，字节 / 秒；没有样本时为 0。 */
  speed: number
  /** 预计剩余秒数；速度未知时没有。 */
  eta?: number
  /** 是秒传完成的。 */
  instant: boolean
  /** 本轮从哪个位置（字节）接着传：暂停、断网或刷新后续传时大于 0，界面显示“从断点 x% 继续”。 */
  resumedFrom: number
  /** 失败、中断时给用户看的原因。 */
  error?: string
  errorCode?: string
  /** 完成后的文件信息。 */
  file?: FileInfo
  /** 调用方附带的数据（例如图片尺寸、要发的消息类型），原样带回。 */
  meta?: Record<string, unknown>
  createdAt: number
  finishedAt?: number
}

/** 桌面端重启后继续上传用的记录（浏览器端不写）。 */
export interface UploadRecord {
  taskId: string
  name: string
  size: number
  lastModified?: number
  /** 本机文件路径（桌面端按路径重新打开文件）；没有路径的上传重启后不能继续。 */
  path?: string
  sha256: string
  target: UploadTarget
  uploadId?: string
  meta?: Record<string, unknown>
  createdAt: number
}

export interface UploadJournal {
  save(rec: UploadRecord): void | Promise<void>
  remove(taskId: string): void | Promise<void>
}

export interface UploadManagerOptions {
  api: FileApi
  /** 整文件哈希；默认浏览器端 Worker（没有 Worker 时主线程）。桌面端换成 Rust 实现。 */
  hasher?: FileHasher
  /** 同时进行的任务数，默认 2。 */
  maxActive?: number
  journal?: UploadJournal
  /** 服务器连不上：文件策略用存下的，不去请求（断电时要等很久才报错）。 */
  offline?: () => boolean
  /** 文件策略存在本机：取到新的就存，重新打开客户端时服务器连不上，用上次存的。 */
  policyStore?: { load(): Promise<FilePolicyResponse | undefined>; save(policy: FilePolicyResponse): Promise<void> }
  /** 以下供单测注入。 */
  now?: () => number
  sleep?: (ms: number, signal?: AbortSignal) => Promise<void>
}

/** 分块失败后的退避（files.md：按 1、2、4 秒退避重试）。 */
export const CHUNK_RETRY_DELAYS = [1000, 2000, 4000] as const
/** 一块传了这么久还是断开：网络太慢。服务端 5 分钟收不完就断开连接，几块（不论是不是同一个文件的）一起传会平分带宽，都传不完。 */
const SLOW_CHUNK_MS = 60_000
/** 被频率限制时等待后重试的次数上限。 */
const RATE_LIMIT_RETRIES = 30
/** 上传会话丢失（过期、找不到）或整文件校验不一致时，最多从头再来几次。 */
const MAX_RESTARTS = 2
/** 速度按最近 5 秒的样本计算。 */
const SPEED_WINDOW_MS = 5000
/** 进度通知的最小间隔（阶段变化不受限）。 */
const EMIT_INTERVAL_MS = 200
/** 文件策略缓存多久。 */
const POLICY_TTL_MS = 5 * 60_000
/** 从来没有取到过策略、又连不上服务器时用：只查默认的大小上限（files.md 的 4 GB）。 */
const DEFAULT_POLICY: FilePolicyResponse = { max_file_size: 4 * 1024 ** 3, type_rule: 'blacklist', extensions: [], chunk_size: 8 * 1024 * 1024, upload_parallel: 3 }

const FORBIDDEN_NAME_CHARS = '/\\:*?"<>|'

/** 文件名里不能有的字符：/ \ : * ? " < > | 和控制字符。 */
function hasForbiddenChar(name: string): boolean {
  for (const ch of name) {
    const code = ch.charCodeAt(0)
    if (code < 0x20 || code === 0x7f || FORBIDDEN_NAME_CHARS.includes(ch)) return true
  }
  return false
}

/** 扩展名：最后一个点之后的部分，小写；没有扩展名时为空串（files.md「GET /api/v1/files/policy」）。 */
export function fileExtension(name: string): string {
  const dot = name.lastIndexOf('.')
  return dot <= 0 || dot === name.length - 1 ? '' : name.slice(dot + 1).toLowerCase()
}

/**
 * 上传前的本地检查（files.md「预检」）：返回给用户看的原因；合规时返回 undefined。
 * 服务端在创建和完成时还会再查一次。
 */
export function uploadProblem(name: string, size: number, policy: FilePolicyResponse | undefined): string | undefined {
  const chars = [...name].length
  if (chars === 0) return '文件名不能为空'
  if (chars > 255) return '文件名太长（最多 255 个字），请改名后再发送'
  if (hasForbiddenChar(name)) return '文件名不能含有 / \\ : * ? " < > | 等字符，请改名后再发送'
  if (size <= 0) return '不能发送空文件'
  if (!policy) return undefined
  if (size > policy.max_file_size) return `文件超过 ${formatFileSize(policy.max_file_size)} 的上限`
  const ext = fileExtension(name)
  const listed = policy.extensions.includes(ext)
  if (policy.type_rule === 'whitelist') {
    if (!ext) return '管理员只允许发送指定类型的文件，没有扩展名的文件不能发送'
    if (!listed) return `管理员不允许发送 .${ext} 文件`
  } else if (ext && listed) {
    return `管理员不允许发送 .${ext} 文件`
  }
  return undefined
}

/** 位图：第 i 块对应第 ⌊i/8⌋ 个字节从高位数起的第 (i mod 8) 位（files.md「位图」）。 */
export function decodeBitmap(base64: string, count: number): boolean[] {
  const out = new Array<boolean>(count).fill(false)
  let raw = ''
  try {
    raw = atob(base64 || '')
  } catch {
    return out
  }
  for (let i = 0; i < count; i++) {
    const byte = raw.charCodeAt(i >> 3)
    if (Number.isNaN(byte)) break
    out[i] = ((byte >> (7 - (i & 7))) & 1) === 1
  }
  return out
}

export function encodeBitmap(bits: boolean[]): string {
  const bytes = new Uint8Array(Math.ceil(bits.length / 8))
  bits.forEach((b, i) => {
    if (b) bytes[i >> 3]! |= 0x80 >> (i & 7)
  })
  let s = ''
  for (const b of bytes) s += String.fromCharCode(b)
  return btoa(s)
}

function base64Bytes(base64: string): Uint8Array {
  const raw = atob(base64)
  const out = new Uint8Array(raw.length)
  for (let i = 0; i < raw.length; i++) out[i] = raw.charCodeAt(i)
  return out
}

function isAbort(err: unknown): boolean {
  return (err instanceof DOMException || err instanceof Error) && err.name === 'AbortError'
}

function abortError(): DOMException {
  return new DOMException('已取消', 'AbortError')
}

/** 网络层失败（断网、超时、服务端 5xx）：可以等一会儿再试。 */
export function isTransient(err: unknown): boolean {
  if (err instanceof ApiError) return err.status >= 500 || err.status === 408 || err.status === 0
  // fetch 断网抛 TypeError；读文件失败是 DOMException（NotReadableError 等），不算网络问题
  return err instanceof TypeError
}

/** 失败原因的用户文案。 */
export function uploadErrorText(err: unknown): string {
  if (err instanceof ApiError) {
    switch (err.code) {
      case CodeFileTooLarge: {
        const max = Number(err.details.max_size)
        return Number.isFinite(max) && max > 0 ? `文件超过 ${formatFileSize(max)} 的上限` : '文件超过大小上限'
      }
      case CodeFileTypeNotAllowed: {
        const ext = String(err.details.ext ?? '')
        return ext ? `管理员不允许发送 .${ext} 文件` : '管理员不允许发送这类文件'
      }
      case CodeNotMember:
        return '你已不在这个会话中，不能发送文件'
      case CodeForbidden:
        return '没有权限上传到这里'
      case CodeFileHashMismatch:
        return '上传的内容与原文件校验不一致，请重新发送'
      case CodeRateLimited:
        return err.details.reason === 'too_many_uploads' ? '未完成的上传太多，请等其他文件传完再发' : '操作太频繁，请稍后再试'
      case 'space_readonly':
        return '你在这个目录只有只读权限'
      case 'space_quota_exceeded':
        return '空间容量不足'
      default:
        return err.msg || '上传失败'
    }
  }
  if (err instanceof DOMException) return '读取文件失败，文件可能已被移动、删除或修改'
  if (err instanceof TypeError) return '网络中断'
  return err instanceof Error && err.message ? err.message : '上传失败'
}

export function defaultSleep(ms: number, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) {
      reject(abortError())
      return
    }
    const t = setTimeout(() => {
      signal?.removeEventListener('abort', onAbort)
      resolve()
    }, ms)
    const onAbort = (): void => {
      clearTimeout(t)
      reject(abortError())
    }
    signal?.addEventListener('abort', onAbort, { once: true })
  })
}

let taskSeq = 0

type Listener = (snap: UploadSnapshot) => void

/** 一个文件的上传。由 UploadManager 创建和调度，界面只读快照、调暂停 / 继续 / 取消。 */
export class UploadTask {
  readonly id: string
  readonly source: UploadSource
  private readonly mgr: UploadManager
  private state: UploadSnapshot
  private sha256?: string
  private uploadId?: string
  private chunkSize = 0
  private received: boolean[] = []
  private parallel = 3
  private ctrl?: AbortController
  private restarts = 0
  private samples: Array<{ t: number; bytes: number }> = []
  private lastEmit = 0

  constructor(mgr: UploadManager, source: UploadSource, target: UploadTarget, opts: { meta?: Record<string, unknown>; sha256?: string; uploadId?: string; id?: string; createdAt?: number }) {
    this.mgr = mgr
    this.source = source
    this.id = opts.id ?? `up-${Date.now().toString(36)}-${(++taskSeq).toString(36)}`
    this.sha256 = opts.sha256
    this.uploadId = opts.uploadId
    this.state = {
      id: this.id,
      name: source.name,
      size: source.size,
      target,
      phase: 'queued',
      hashed: opts.sha256 ? source.size : 0,
      sent: 0,
      speed: 0,
      instant: false,
      resumedFrom: 0,
      meta: opts.meta,
      createdAt: opts.createdAt ?? mgr.now(),
    }
  }

  get snapshot(): UploadSnapshot {
    return this.state
  }

  get phase(): UploadPhase {
    return this.state.phase
  }

  /** 正在占用并发名额（算哈希、传分块、等服务端校验）。 */
  get active(): boolean {
    return this.state.phase === 'hashing' || this.state.phase === 'uploading' || this.state.phase === 'completing'
  }

  /** 暂停：只在上传分块时可以；正在发的块中止，下次重传。 */
  pause(): void {
    if (this.state.phase !== 'uploading' && this.state.phase !== 'queued') return
    this.set({ phase: 'paused', speed: 0, eta: undefined })
    this.ctrl?.abort()
    this.mgr.pump()
  }

  /** 继续：暂停、网络中断或可以重试的失败之后。 */
  resume(): void {
    if (this.state.phase !== 'paused' && this.state.phase !== 'interrupted' && this.state.phase !== 'failed') return
    this.set({ phase: 'queued', error: undefined, errorCode: undefined })
    this.mgr.pump()
  }

  /** 取消：删除服务端的上传会话和已收到的块。 */
  cancel(): void {
    if (this.state.phase === 'done' || this.state.phase === 'canceled') return
    this.set({ phase: 'canceled', speed: 0, eta: undefined, finishedAt: this.mgr.now() })
    this.ctrl?.abort()
    if (this.uploadId) this.mgr.dropSession(this.uploadId)
    void this.mgr.journal?.remove(this.id)
    this.mgr.pump()
  }

  /** @internal 还用着这个服务端会话。 */
  uses(uploadId: string): boolean {
    return this.uploadId === uploadId && this.state.phase !== 'done' && this.state.phase !== 'canceled'
  }

  /** 由 UploadManager 调用：开始或接着跑。 */
  async run(): Promise<void> {
    const ctrl = new AbortController()
    this.ctrl = ctrl
    const signal = ctrl.signal
    this.samples = []
    try {
      for (;;) {
        if (!this.sha256) {
          this.set({ phase: 'hashing', hashed: 0 })
          const sha256 = await this.mgr.hasher(this.source, {
            signal,
            onProgress: (done) => this.set({ hashed: done }, false),
          })
          this.sha256 = sha256
          this.mgr.remember(this.source, sha256)
          this.set({ hashed: this.source.size })
          this.journal()
        }
        this.set({ phase: 'uploading', speed: 0, eta: undefined })
        if ((await this.upload(signal)) !== 'rehash') return
      }
    } catch (err) {
      if (isAbort(err) || signal.aborted) return // 暂停、取消：阶段已经由调用方设好
      if (isTransient(err)) {
        this.set({ phase: 'interrupted', speed: 0, eta: undefined, error: this.interruptText(), errorCode: 'network' })
      } else {
        this.set({
          phase: 'failed',
          speed: 0,
          eta: undefined,
          error: uploadErrorText(err),
          errorCode: err instanceof ApiError ? err.code : 'read_failed',
          finishedAt: this.mgr.now(),
        })
      }
    } finally {
      if (this.ctrl === ctrl) this.ctrl = undefined
      this.mgr.pump()
    }
  }

  /** 上传直到完成；返回 rehash 表示整文件校验不一致、要重新计算校验值。 */
  private async upload(signal: AbortSignal): Promise<'rehash' | undefined> {
    for (;;) {
      const session = await this.openSession(signal)
      if (!session) continue // 会话丢了，重新创建
      if (session.status === 'completed' && session.file) {
        this.finish(session.file, false)
        return undefined
      }
      if (session.status === 'challenge' && session.challenge) {
        const done = await this.answerChallenge(session, signal)
        if (done?.file) {
          this.finish(done.file, true)
          return undefined
        }
      }
      this.set({ resumedFrom: this.state.sent })
      if ((await this.sendChunks(signal)) === 'restart') continue
      this.set({ phase: 'completing', speed: 0, eta: undefined })
      const done = await this.completeUpload(signal)
      if (done === 'restart') {
        if (!this.sha256) return 'rehash'
        this.set({ phase: 'uploading' })
        continue
      }
      this.finish(done, false)
      return undefined
    }
  }

  private interruptText(): string {
    const pct = this.state.size > 0 ? Math.floor((this.state.sent / this.state.size) * 100) : 0
    return `网络中断，已暂停在 ${pct}%`
  }

  /** 创建或取回上传会话，同步本地位图。返回 undefined 表示会话已丢失、需要重新创建。 */
  private async openSession(signal: AbortSignal): Promise<UploadSession | undefined> {
    let session: UploadSession
    if (this.uploadId) {
      try {
        session = await this.retry(() => this.mgr.api.getUpload(this.uploadId!), signal)
      } catch (err) {
        if (this.sessionLost(err)) return undefined
        throw err
      }
    } else {
      const t = this.state.target
      const req: UploadCreateRequest = {
        name: this.source.name,
        size: this.source.size,
        sha256: this.sha256!,
        purpose: t.purpose,
        conv_id: t.conv_id,
        space_id: t.space_id,
        parent_id: t.parent_id ?? undefined,
      }
      session = await this.retry(async () => {
        const made = await this.mgr.api.createUpload(req)
        // 等响应时取消了，那时还不知道会话编号，在这里补删；只是暂停的先记下，之后取消时才删得掉
        if (this.phase === 'canceled') this.mgr.dropSession(made.upload_id)
        else this.uploadId = made.upload_id
        return made
      }, signal)
    }
    this.adopt(session)
    return session
  }

  /** 会话过期或找不到：丢掉 upload_id，用相同参数重新创建（服务端会取回未过期的原会话）。 */
  private sessionLost(err: unknown): boolean {
    if (!(err instanceof ApiError)) return false
    if (err.code !== CodeFileUploadExpired && err.code !== CodeNotFound) return false
    if (this.restarts >= MAX_RESTARTS) return false
    this.restarts++
    this.uploadId = undefined
    this.received = []
    this.set({ sent: 0 })
    return true
  }

  private adopt(session: UploadSession): void {
    this.uploadId = session.upload_id
    this.chunkSize = session.chunk_size
    this.parallel = Math.max(1, Math.min(6, session.parallel || 3))
    this.received = decodeBitmap(session.received, session.chunk_count)
    this.set({ sent: this.receivedBytes() })
    this.journal()
  }

  private receivedBytes(): number {
    let bytes = 0
    this.received.forEach((ok, i) => {
      if (ok) bytes += this.chunkLength(i)
    })
    return bytes
  }

  private chunkLength(i: number): number {
    return Math.max(0, Math.min(this.chunkSize, this.source.size - i * this.chunkSize))
  }

  /** 秒传应答。答对返回完成的会话；答错（会话已转为分块上传）或状态已变返回 undefined。 */
  private async answerChallenge(session: UploadSession, signal: AbortSignal): Promise<UploadSession | undefined> {
    const ch = session.challenge!
    const bytes = new Uint8Array(await this.source.slice(ch.offset, ch.offset + ch.length))
    const answer = await sha256Of(base64Bytes(ch.nonce), bytes)
    if (signal.aborted) throw abortError()
    try {
      const done = await this.retry(() => this.mgr.api.proof(session.upload_id, answer), signal)
      if (done.status === 'completed') return done
      this.adopt(done)
      return undefined
    } catch (err) {
      if (err instanceof ApiError && (err.code === CodeFileUploadProofFailed || err.code === CodeConflict)) {
        // 答错：会话已转为 uploading；状态变了：重新取一次位图
        const fresh = await this.retry(() => this.mgr.api.getUpload(session.upload_id), signal)
        if (fresh.status === 'completed') return fresh
        this.adopt(fresh)
        return undefined
      }
      throw err
    }
  }

  /** 按建议并发上传缺的块。返回 restart 表示会话已丢失或已完成，需要回到循环开头。 */
  private async sendChunks(signal: AbortSignal): Promise<'ok' | 'restart'> {
    const missing: number[] = []
    this.received.forEach((ok, i) => {
      if (!ok) missing.push(i)
    })
    if (missing.length === 0) return 'ok'
    const round = new AbortController()
    const stop = (): void => round.abort()
    signal.addEventListener('abort', stop)
    let failure: unknown
    const lane = async (_: unknown, n: number): Promise<void> => {
      while (failure === undefined && missing.length && n < this.width()) {
        const i = missing.shift()!
        try {
          if (!(await this.sendChunk(i, n, round.signal))) missing.unshift(i)
        } catch (err) {
          // 先失败的那块是原因；其余被连带中止的块不算
          if (failure === undefined) failure = err
          round.abort()
        }
      }
    }
    try {
      // 减到一次一块时，第一路可能已经收工：交回来的再起一轮
      while (failure === undefined && missing.length) await Promise.all(Array.from({ length: Math.min(this.width(), missing.length) }, lane))
    } finally {
      signal.removeEventListener('abort', stop)
    }
    if (signal.aborted) throw abortError()
    if (failure === undefined) return 'ok'
    if (failure instanceof ApiError && failure.code === CodeConflict) return 'restart' // 会话已完成：重新取一次
    if (this.sessionLost(failure)) return 'restart'
    throw failure
  }

  private width(): number {
    return this.mgr.slow ? 1 : this.parallel
  }

  /** 第 n 路传第 i 块；返回 false 表示没传成、要减少同时传的块数，这一块交给第一路。 */
  private async sendChunk(i: number, n: number, signal: AbortSignal): Promise<boolean> {
    const start = i * this.chunkSize
    const body = await this.source.slice(start, start + this.chunkLength(i))
    if (signal.aborted) throw abortError()
    const sha = await sha256Of(new Uint8Array(body))
    let limited = 0
    for (let attempt = 0; ; attempt++) {
      if (n >= this.width()) return false
      await this.mgr.enter(signal)
      const began = this.mgr.now() // 排队等的时间不算
      try {
        await this.mgr.api.putChunk(this.uploadId!, i, body, sha, signal).finally(() => this.mgr.leave())
        this.received[i] = true
        this.addSample(body.byteLength)
        this.set({ sent: this.state.sent + body.byteLength }, false)
        return true
      } catch (err) {
        if (isAbort(err) || signal.aborted) throw err
        if (err instanceof ApiError && err.code === CodeRateLimited && limited < RATE_LIMIT_RETRIES) {
          limited++
          attempt--
          await this.mgr.sleep(1000, signal)
          continue
        }
        if (isTransient(err)) {
          if (this.mgr.now() - began >= SLOW_CHUNK_MS) this.mgr.slow = true
          if (n >= this.width()) return false
        }
        const retryable = isTransient(err) || (err instanceof ApiError && err.code === CodeFileChunkHashMismatch)
        if (!retryable || attempt >= CHUNK_RETRY_DELAYS.length) throw err
        await this.mgr.sleep(CHUNK_RETRY_DELAYS[attempt]!, signal)
      }
    }
  }

  /** 完成上传。返回 restart：有块没收到（重新取位图）或整文件校验不一致（从头再算）。 */
  private async completeUpload(signal: AbortSignal): Promise<FileInfo | 'restart'> {
    try {
      const done = await this.retry(() => this.mgr.api.complete(this.uploadId!, signal), signal)
      if (done.file) return done.file
      throw new ApiError(500, 'internal', '服务端没有返回文件信息')
    } catch (err) {
      if (err instanceof ApiError && err.code === CodeFileUploadIncomplete) return 'restart'
      if (err instanceof ApiError && err.code === CodeFileHashMismatch && this.restarts < MAX_RESTARTS) {
        // 会话和已收到的块已被删除：文件可能在上传期间被改过，重新计算校验值再传
        this.restarts++
        this.sha256 = undefined
        this.uploadId = undefined
        this.received = []
        this.set({ sent: 0 })
        return 'restart'
      }
      if (this.sessionLost(err)) return 'restart'
      throw err
    }
  }

  /** 创建、续传查询、秒传应答、完成：网络错误按 1、2、4 秒退避，频率限制等 1 秒。 */
  private async retry<T>(fn: () => Promise<T>, signal: AbortSignal): Promise<T> {
    let limited = 0
    for (let attempt = 0; ; attempt++) {
      if (signal.aborted) throw abortError()
      try {
        const res = await fn()
        if (signal.aborted) throw abortError() // 等响应时取消、暂停了：不能再接着传，更不能算传完
        return res
      } catch (err) {
        if (isAbort(err) || signal.aborted) throw err
        if (err instanceof ApiError && err.code === CodeRateLimited && err.details.reason !== 'too_many_uploads' && limited < RATE_LIMIT_RETRIES) {
          limited++
          attempt--
          await this.mgr.sleep(1000, signal)
          continue
        }
        if (!isTransient(err) || attempt >= CHUNK_RETRY_DELAYS.length) throw err
        await this.mgr.sleep(CHUNK_RETRY_DELAYS[attempt]!, signal)
      }
    }
  }

  private addSample(bytes: number): void {
    const t = this.mgr.now()
    this.samples.push({ t, bytes })
    while (this.samples.length > 1 && t - this.samples[0]!.t > SPEED_WINDOW_MS) this.samples.shift()
  }

  private speedNow(): number {
    if (this.samples.length < 2) return 0
    const first = this.samples[0]!
    const last = this.samples[this.samples.length - 1]!
    const ms = last.t - first.t
    if (ms <= 0) return 0
    const bytes = this.samples.slice(1).reduce((n, s) => n + s.bytes, 0)
    return (bytes * 1000) / ms
  }

  private finish(file: FileInfo, instant: boolean): void {
    this.set({
      phase: 'done',
      file,
      instant,
      sent: this.source.size,
      speed: 0,
      eta: undefined,
      error: undefined,
      errorCode: undefined,
      finishedAt: this.mgr.now(),
    })
    void this.mgr.journal?.remove(this.id)
  }

  private journal(): void {
    if (!this.mgr.journal || !this.sha256) return
    void this.mgr.journal.save({
      taskId: this.id,
      name: this.source.name,
      size: this.source.size,
      lastModified: this.source.lastModified,
      path: this.source.path,
      sha256: this.sha256,
      target: this.state.target,
      uploadId: this.uploadId,
      meta: this.state.meta,
      createdAt: this.state.createdAt,
    })
  }

  /** 更新快照并通知；force 为 false 时进度类变化按 200 毫秒节流。 */
  private set(patch: Partial<UploadSnapshot>, force = true): void {
    const next = { ...this.state, ...patch }
    if (next.phase === 'uploading') {
      next.speed = this.speedNow()
      next.eta = next.speed > 0 ? Math.ceil((next.size - next.sent) / next.speed) : undefined
    }
    this.state = next
    const now = this.mgr.now()
    if (!force && now - this.lastEmit < EMIT_INTERVAL_MS) return
    this.lastEmit = now
    this.mgr.emit(this)
  }
}

/** 上传队列：排队、并发、网络恢复后继续。一个客户端一个实例。 */
export class UploadManager {
  readonly api: FileApi
  readonly hasher: FileHasher
  readonly journal?: UploadJournal
  readonly now: () => number
  readonly sleep: (ms: number, signal?: AbortSignal) => Promise<void>
  private readonly maxActive: number
  private readonly offline: () => boolean
  private readonly policyStore: UploadManagerOptions['policyStore']
  private readonly tasks: UploadTask[] = []
  private readonly listeners = new Set<Listener>()
  /** 同一个 File 对象再发一次时不用重新算哈希。 */
  private readonly known = new WeakMap<object, string>()
  private policyCache?: { at: number; value: FilePolicyResponse }
  /** @internal 网络太慢，全部上传合计一次只传一块；没有正在传的任务时恢复。 */
  slow = false
  /** 正在发的块数，和等着发的。 */
  private sending = 0
  private waiting: Array<() => void> = []

  constructor(options: UploadManagerOptions) {
    this.api = options.api
    this.hasher = options.hasher ?? defaultFileHasher()
    this.journal = options.journal
    this.maxActive = Math.max(1, options.maxActive ?? 2)
    this.offline = options.offline ?? (() => false)
    this.policyStore = options.policyStore
    this.now = options.now ?? (() => Date.now())
    this.sleep = options.sleep ?? defaultSleep
  }

  onChange(cb: Listener): () => void {
    this.listeners.add(cb)
    return () => this.listeners.delete(cb)
  }

  /** 文件策略（缓存 5 分钟）；取不到时用本机存的，都没有时返回 undefined，只做文件名和空文件的检查。 */
  async policy(): Promise<FilePolicyResponse | undefined> {
    const c = this.policyCache
    if (c && this.now() - c.at < POLICY_TTL_MS) return c.value
    if (!this.offline()) {
      try {
        const value = await this.api.policy()
        this.policyCache = { at: this.now(), value }
        void this.policyStore?.save(value).catch(() => undefined)
        return value
      } catch {
        // 用上次的
      }
    }
    return c?.value ?? (await this.policyStore?.load().catch(() => undefined)) ?? (this.offline() ? DEFAULT_POLICY : undefined)
  }

  /** 上传前的本地检查：返回给用户看的原因，合规时返回 undefined。 */
  async check(source: Pick<UploadSource, 'name' | 'size'>): Promise<string | undefined> {
    return uploadProblem(source.name, source.size, await this.policy())
  }

  /** 加入一个上传。meta 原样出现在快照里。 */
  add(source: UploadSource, target: UploadTarget, meta?: Record<string, unknown>): UploadTask {
    const sha256 = source.blob ? this.known.get(source.blob) : undefined
    const task = new UploadTask(this, source, target, { meta, sha256 })
    this.tasks.push(task)
    this.emit(task)
    this.pump()
    return task
  }

  /** 桌面端重启后按记录恢复（文件用路径重新打开，由桌面端提供 source）。 */
  restore(rec: UploadRecord, source: UploadSource): UploadTask {
    const task = new UploadTask(this, source, rec.target, {
      id: rec.taskId,
      meta: rec.meta,
      sha256: rec.sha256,
      uploadId: rec.uploadId,
      createdAt: rec.createdAt,
    })
    this.tasks.push(task)
    this.emit(task)
    this.pump()
    return task
  }

  get(id: string): UploadTask | undefined {
    return this.tasks.find((t) => t.id === id)
  }

  list(): UploadSnapshot[] {
    return this.tasks.map((t) => t.snapshot)
  }

  /** 从列表里去掉已结束的任务（完成、失败、取消）。 */
  remove(id: string): void {
    const i = this.tasks.findIndex((t) => t.id === id)
    if (i < 0) return
    const t = this.tasks[i]!
    if (t.active || t.phase === 'queued') return
    this.tasks.splice(i, 1)
  }

  /** 网络恢复（连接回到在线）：网络中断停下的任务接着传。 */
  networkRestored(): void {
    for (const t of this.tasks) if (t.phase === 'interrupted') t.resume()
  }

  /** @internal 记下算好的校验值：同一个 File 对象再发一次时不用重算。 */
  remember(source: UploadSource, sha256: string): void {
    if (source.blob) this.known.set(source.blob, sha256)
  }

  /** @internal 发一块之前：网络太慢时等前面的都发完。暂停、取消时不再等。 */
  async enter(signal: AbortSignal): Promise<void> {
    while (!signal.aborted && this.slow && this.sending > 0) {
      await new Promise<void>((resolve) => {
        const go = (): void => {
          signal.removeEventListener('abort', go)
          resolve()
        }
        signal.addEventListener('abort', go)
        this.waiting.push(go)
      })
    }
    if (signal.aborted) throw abortError()
    this.sending++
  }

  /** @internal 发完一块（不论成没成）。 */
  leave(): void {
    this.sending--
    for (const go of this.waiting.splice(0)) go()
  }

  /** @internal 取消后删服务端的上传会话。同一个文件往同一处发两次用的是同一个会话，别的任务还要用就不删。 */
  dropSession(uploadId: string): void {
    if (this.tasks.some((t) => t.uses(uploadId))) return
    void this.api.cancelUpload(uploadId).catch(() => undefined)
  }

  /** @internal 调度：空出名额就按加入顺序开始排队的任务。 */
  pump(): void {
    let active = this.tasks.filter((t) => t.active).length
    for (const t of this.tasks) {
      if (active >= this.maxActive) break
      if (t.phase !== 'queued') continue
      active++
      // run 一开始就把阶段改成 hashing / uploading，占住名额
      void t.run()
    }
    if (!active) this.slow = false
  }

  /** @internal */
  emit(task: UploadTask): void {
    const snap = task.snapshot
    for (const cb of [...this.listeners]) cb(snap)
  }
}
