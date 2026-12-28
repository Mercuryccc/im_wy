/**
 * 桌面端下载（浏览器端把一次性票据的地址交给浏览器，不走这里）：一段一段从服务器取，交给 Rust 写进临时文件，
 * 下完核对大小和 SHA-256，对得上才改成用户选的名字。
 *
 * - 断开后从临时文件已有的长度接着下：带登录令牌、Range 和 If-Range。文件变了服务端返回整个文件，这时从头下；
 * - 桌面端的 RestClient 不管刷新令牌（会话自己按时换），正好换着的时候是 401：和网络问题、服务器出错一样按 1、2、4 秒重试，
 *   每次用当时的令牌；仍不行就停在中断，连接恢复（networkRestored）或手动继续时接着下；
 * - 一个位置始终只有一个任务，两个任务不会写同一个临时文件；
 * - 同时最多 2 个，其余排队：WebView 对一台服务器只开 6 个连接，要给别的请求留着。
 */
import type { FileApi } from './file-api'
import { ApiError, IncompleteError } from './rest'
import { CHUNK_RETRY_DELAYS, defaultSleep, isTransient } from './upload'

/** 临时文件的读写（桌面端由 Rust 实现，desktop/src-tauri/src/plugins/partial.rs）。 */
export interface DownloadSink {
  /** 认出这个位置上现在是哪一份文件，没有文件时为 null。 */
  target(path: string): Promise<string | null>
  /** 建好或接着用临时文件，返回已经写下多少字节。 */
  open(path: string, sha256: string, size: number): Promise<number>
  write(path: string, sha256: string, offset: number, data: ArrayBuffer): Promise<void>
  /**
   * 核对后改名，返回实际保存的路径：位置上的文件不是 replace（选位置时 target 的结果）那一份时，换个名字保存。
   * 内容对不上时删掉临时文件，返回 null。
   */
  finish(path: string, sha256: string, size: number, replace: string | null): Promise<string | null>
  discard(path: string, sha256: string): Promise<void>
}

export type DownloadPhase = 'queued' | 'running' | 'checking' | 'interrupted' | 'failed' | 'done' | 'canceled'

export interface DownloadSnapshot {
  id: string
  fileId: number
  name: string
  /** 保存到哪里；下完后是实际保存的路径，可能换过名字。 */
  path: string
  size: number
  /** 已写进临时文件的字节数。 */
  received: number
  /** 最近几秒的速度，字节 / 秒；没有样本时为 0。 */
  speed: number
  phase: DownloadPhase
  /** 中断、失败的原因：ApiError、写文件出错等。 */
  error?: unknown
  createdAt: number
  finishedAt?: number
}

export interface DownloadManagerOptions {
  api: Pick<FileApi, 'info' | 'downloadPart'>
  sink: DownloadSink
  /** 一段多大，默认 8 MB。断开时没取完的这一段要重取。 */
  segment?: number
  maxActive?: number
  /** 以下供单测注入。 */
  now?: () => number
  sleep?: (ms: number, signal?: AbortSignal) => Promise<void>
}

/** 下载途中文件变了、下完核对不上时，最多从头再来几次。 */
const MAX_RESTARTS = 2
/** 被频率限制时等待后重试的次数上限。 */
const RATE_LIMIT_RETRIES = 30
const SPEED_WINDOW_MS = 5000
/** 同一处连着几轮（每轮已重试 3 次）取内容都是服务器出错或收不全，就不再当作中断。 */
const MAX_STUCK = 3

/** 内容对不上、收不全、一直取不到：message 直接给用户看。 */
export class DownloadMismatch extends Error {}

interface Task {
  snap: DownloadSnapshot
  abort: AbortController
  /** 取消时失败：不等还没回来的请求，收尾完马上让出位置。 */
  canceled: Promise<never>
  /** 临时文件属于哪份内容；还没建时没有。 */
  opened?: string
  /** 最近一次选位置时那里是哪一份文件：下完时只有它能被换掉。 */
  replace: Promise<string | null>
  /** 连着几轮停在 at 这一处，都是服务器出错或收不全。 */
  stuck: { at: number; times: number }
  /** 这一轮已经取到文件信息，在取内容。 */
  located: boolean
  /** 正在跑：取消时由它自己收尾，免得删了临时文件又被写出来。 */
  running: boolean
  samples: Array<{ t: number; at: number }>
}

/** 中断的原因：连得上服务器、但它出错、没给全、不认令牌的，不说成网络问题——长连接没断，不会自己恢复。 */
export function interruptReason(s: DownloadSnapshot): '网络中断' | '服务器出错' {
  return isServerError(s.error) || s.error instanceof IncompleteError || isExpired(s.error) ? '服务器出错' : '网络中断'
}

const isServerError = (e: unknown): boolean => e instanceof ApiError && e.status >= 500
/** 令牌正在换，或者一时没换成。登录真没了的话，会话停止时会整个清掉。 */
const isExpired = (e: unknown): boolean => e instanceof ApiError && e.status === 401
const samePath = (a: string, b: string): boolean => a.toLowerCase() === b.toLowerCase()

export class DownloadManager {
  private readonly tasks = new Map<string, Task>()
  /** 已经取消、还没收尾的：在删临时文件，或者退出登录时正在核对。 */
  private readonly leaving = new Set<Task>()
  private readonly listeners = new Set<(s: DownloadSnapshot) => void>()
  private readonly api: DownloadManagerOptions['api']
  private readonly sink: DownloadSink
  private readonly segment: number
  private readonly maxActive: number
  private readonly now: () => number
  private readonly sleep: NonNullable<DownloadManagerOptions['sleep']>
  private active = 0
  private seq = 0

  constructor(options: DownloadManagerOptions) {
    this.api = options.api
    this.sink = options.sink
    this.segment = options.segment ?? 8 * 1024 * 1024
    this.maxActive = options.maxActive ?? 2
    this.now = options.now ?? Date.now
    this.sleep = options.sleep ?? defaultSleep
  }

  onChange(cb: (s: DownloadSnapshot) => void): () => void {
    this.listeners.add(cb)
    return () => this.listeners.delete(cb)
  }

  /** 占着这个位置的任务（Windows 的路径不分大小写）；取消了还没收尾的也算，phase 是 canceled。失败的不算。 */
  holder(path: string): DownloadSnapshot | undefined {
    return [...this.tasks.values(), ...this.leaving].find((t) => t.snap.phase !== 'failed' && samePath(t.snap.path, path))?.snap
  }

  /** 位置要先用 holder 看过没有被占着。那里失败过的旧任务由这个接替：内容一样时接着它的临时文件下。 */
  add(file: { id: number; name: string; size: number }, path: string): DownloadSnapshot {
    const id = `dl${++this.seq}`
    const snap: DownloadSnapshot = {
      id, fileId: file.id, name: file.name, path, size: file.size, received: 0, speed: 0, phase: 'queued', createdAt: this.now(),
    }
    const old = [...this.tasks.values()].find((t) => samePath(t.snap.path, path))
    const abort = new AbortController()
    const canceled = new Promise<never>((_, reject) => abort.signal.addEventListener('abort', () => reject(abort.signal.reason as Error)))
    canceled.catch(() => undefined)
    const task: Task = {
      snap, abort, canceled, running: false, samples: [], stuck: { at: 0, times: 0 }, located: false,
      opened: old?.opened, replace: this.target(path),
    }
    if (old) {
      old.opened = undefined
      this.drop(old)
    }
    this.tasks.set(id, task)
    this.set(task, {})
    this.pump()
    return task.snap
  }

  /** 用户又选了一次同一个位置（同意了替换）：那里现在的文件可以换掉。自己接着下的、点“继续”的没有问过，不能调用。 */
  retarget(id: string): void {
    const t = this.tasks.get(id)
    if (t) t.replace = this.target(t.snap.path)
  }

  private target(path: string): Promise<string | null> {
    return this.sink.target(path).catch(() => null)
  }

  /** 中断或失败的接着下。 */
  resume(id: string): void {
    const t = this.tasks.get(id)
    if (!t || (t.snap.phase !== 'interrupted' && t.snap.phase !== 'failed')) return
    this.set(t, { phase: 'queued', error: undefined })
    this.pump()
  }

  /** 网络恢复：中断的接着下。 */
  networkRestored(): void {
    for (const t of this.tasks.values()) if (t.snap.phase === 'interrupted') this.resume(t.snap.id)
  }

  /** 取消并删掉临时文件。正在核对的来不及取消。 */
  cancel(id: string): void {
    const t = this.tasks.get(id)
    if (t && t.snap.phase !== 'checking') this.drop(t)
  }

  /** 退出登录：全部取消。 */
  reset(): void {
    for (const t of [...this.tasks.values()]) this.drop(t)
  }

  private drop(t: Task): void {
    this.tasks.delete(t.snap.id)
    this.set(t, { phase: 'canceled' })
    t.abort.abort()
    this.leaving.add(t)
    if (!t.running) void this.discard(t).finally(() => this.leaving.delete(t))
  }

  private async discard(t: Task): Promise<void> {
    const sha256 = t.opened
    t.opened = undefined
    if (sha256) await this.sink.discard(t.snap.path, sha256).catch(() => undefined)
  }

  private set(t: Task, patch: Partial<DownloadSnapshot>): void {
    t.snap = { ...t.snap, ...patch }
    for (const cb of this.listeners) cb(t.snap)
  }

  private pump(): void {
    for (const t of this.tasks.values()) {
      if (this.active >= this.maxActive) return
      if (t.snap.phase !== 'queued' || t.running) continue
      this.active++
      t.running = true
      void this.run(t).finally(() => {
        this.active--
        t.running = false
        this.leaving.delete(t)
        this.pump()
      })
    }
  }

  private async run(t: Task): Promise<void> {
    this.set(t, { phase: 'running' })
    t.samples = []
    try {
      const path = await this.fetchAll(t)
      // 改名以后才取消（退出登录）的：文件已经在那里了，记录不再显示
      if (t.abort.signal.aborted) return
      this.tasks.delete(t.snap.id)
      this.set(t, { phase: 'done', path, speed: 0, finishedAt: this.now() })
    } catch (e) {
      if (t.abort.signal.aborted) return this.discard(t)
      if (isTransient(e) || isExpired(e)) {
        if (!this.isStuck(t, e)) return this.set(t, { phase: 'interrupted', speed: 0, error: e })
        const error = new DownloadMismatch(
          e instanceof IncompleteError ? '几次都没有取到完整的内容，文件可能已损坏，请联系管理员' : '服务器一直出错，请稍后重试；还不行请联系管理员',
        )
        return this.set(t, { phase: 'failed', speed: 0, error, finishedAt: this.now() })
      }
      // 撤回、过期、没有权限的再也下不到；其余（磁盘满、频率限制）留着临时文件，重试时接着下
      if (e instanceof ApiError && (e.status === 404 || e.status === 410)) await this.discard(t)
      if (!t.abort.signal.aborted) this.set(t, { phase: 'failed', speed: 0, error: e, finishedAt: this.now() })
    }
  }

  /** 停在同一处的轮数；够了就清零，用户再点重试时重新数。连文件信息都没取到的不数：是服务器的问题，和这个文件无关。 */
  private isStuck(t: Task, e: unknown): boolean {
    const server = e instanceof IncompleteError || isServerError(e)
    if (server && !t.located) return false
    const at = t.snap.received
    const times = server ? (t.stuck.at === at ? t.stuck.times : 0) + 1 : 0
    t.stuck = { at, times: times % MAX_STUCK }
    return times >= MAX_STUCK
  }

  private async fetchAll(t: Task): Promise<string> {
    const { signal } = t.abort
    const { fileId, path } = t.snap
    for (let restarts = 0; ; restarts++) {
      t.located = false
      const { sha256, size } = await this.retry(t, () => this.api.info(fileId))
      if (t.opened && t.opened !== sha256) await this.discard(t)
      signal.throwIfAborted()
      t.opened = sha256
      t.located = true
      let at = await this.sink.open(path, sha256, size)
      signal.throwIfAborted()
      this.set(t, { size, received: at })
      t.samples = [{ t: this.now(), at }]
      let changed = false
      while (at < size) {
        const end = Math.min(at + this.segment, size)
        const from = at
        const data = await this.retry(t, () => this.api.downloadPart(fileId, from, end, sha256, signal))
        signal.throwIfAborted()
        if (!data) {
          changed = true
          break
        }
        await this.sink.write(path, sha256, at, data)
        signal.throwIfAborted()
        at = end
        this.progress(t, at)
      }
      if (!changed) {
        this.set(t, { phase: 'checking', speed: 0 })
        const saved = await this.sink.finish(path, sha256, size, await t.replace)
        if (saved) return saved
        signal.throwIfAborted()
      }
      await this.discard(t)
      signal.throwIfAborted()
      if (restarts >= MAX_RESTARTS) {
        throw new DownloadMismatch(changed ? '文件一直在变动，请稍后重试' : '下载的内容和服务器上的不一致，请重试')
      }
      this.set(t, { phase: 'running', received: 0 })
    }
  }

  private progress(t: Task, at: number): void {
    const now = this.now()
    t.samples.push({ t: now, at })
    while (t.samples.length > 2 && now - t.samples[0]!.t > SPEED_WINDOW_MS) t.samples.shift()
    const first = t.samples[0]!
    this.set(t, { received: at, speed: now > first.t ? ((at - first.at) * 1000) / (now - first.t) : 0 })
  }

  private async retry<T>(t: Task, fn: () => Promise<T>): Promise<T> {
    const { signal } = t.abort
    let limited = 0
    for (let attempt = 0; ; ) {
      signal.throwIfAborted()
      try {
        return await Promise.race([fn(), t.canceled])
      } catch (e) {
        if (e instanceof ApiError && e.status === 429 && limited < RATE_LIMIT_RETRIES) {
          limited++
          await this.sleep(1000, signal)
          continue
        }
        if (!(isTransient(e) || isExpired(e)) || attempt >= CHUNK_RETRY_DELAYS.length) throw e
        await this.sleep(CHUNK_RETRY_DELAYS[attempt++]!, signal)
      }
    }
  }
}
