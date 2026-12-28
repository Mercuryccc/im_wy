/**
 * 桌面端下载（浏览器端把一次性票据的地址交给浏览器，不走这里）：一段一段从服务器取，交给 Rust 写进临时文件，
 * 下完核对大小和 SHA-256，对得上才改成用户选的名字。
 *
 * - 断开后从临时文件已有的长度接着下：带登录令牌、Range 和 If-Range。文件变了服务端返回整个文件，这时从头下；
 * - 登录过期由 RestClient 刷新后重试；网络问题按 1、2、4 秒重试，仍不行就停在“网络中断”，
 *   连接恢复（networkRestored）或手动继续时接着下；
 * - 同时最多 2 个，其余排队：WebView 对一台服务器只开 6 个连接，要给别的请求留着。
 */
import type { FileApi } from './file-api'
import { ApiError } from './rest'
import { CHUNK_RETRY_DELAYS, defaultSleep, isTransient } from './upload'

/** 临时文件的读写（桌面端由 Rust 实现，desktop/src-tauri/src/plugins/partial.rs）。 */
export interface DownloadSink {
  /** 建好或接着用临时文件，返回已经写下多少字节。 */
  open(path: string, sha256: string, size: number): Promise<number>
  write(path: string, sha256: string, offset: number, data: ArrayBuffer): Promise<void>
  /** 核对后改名；内容对不上时删掉临时文件，返回 false。 */
  finish(path: string, sha256: string, size: number): Promise<boolean>
  discard(path: string, sha256: string): Promise<void>
}

export type DownloadPhase = 'queued' | 'running' | 'checking' | 'interrupted' | 'failed' | 'done' | 'canceled'

export interface DownloadSnapshot {
  id: string
  fileId: number
  name: string
  /** 保存到哪里。 */
  path: string
  size: number
  /** 已写进临时文件的字节数。 */
  received: number
  /** 最近几秒的速度，字节 / 秒；没有样本时为 0。 */
  speed: number
  phase: DownloadPhase
  /** 失败的原因：ApiError、写文件出错等。 */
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

/** 内容对不上：message 直接给用户看。 */
export class DownloadMismatch extends Error {}

interface Task {
  snap: DownloadSnapshot
  abort: AbortController
  /** 临时文件属于哪份内容；还没建时没有。 */
  opened?: string
  /** 正在跑：取消时由它自己收尾，免得删了临时文件又被写出来。 */
  running: boolean
  samples: Array<{ t: number; at: number }>
}

const UNFINISHED: ReadonlySet<DownloadPhase> = new Set(['queued', 'running', 'checking', 'interrupted'])

export class DownloadManager {
  private readonly tasks = new Map<string, Task>()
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

  /** 正在往这个位置下载（Windows 的路径不分大小写）：两个任务不能写同一个文件。 */
  busy(path: string): boolean {
    return [...this.tasks.values()].some((t) => UNFINISHED.has(t.snap.phase) && t.snap.path.toLowerCase() === path.toLowerCase())
  }

  add(file: { id: number; name: string; size: number }, path: string): DownloadSnapshot {
    const id = `dl${++this.seq}`
    const snap: DownloadSnapshot = {
      id, fileId: file.id, name: file.name, path, size: file.size, received: 0, speed: 0, phase: 'queued', createdAt: this.now(),
    }
    const task: Task = { snap, abort: new AbortController(), running: false, samples: [] }
    this.tasks.set(id, task)
    this.set(task, {})
    this.pump()
    return task.snap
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
    if (!t.running) void this.discard(t)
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
        this.pump()
      })
    }
  }

  private async run(t: Task): Promise<void> {
    this.set(t, { phase: 'running' })
    t.samples = []
    try {
      await this.fetchAll(t)
      // 改名以后才取消（退出登录）的：文件已经在那里了，记录不再显示
      if (t.abort.signal.aborted) return
      this.tasks.delete(t.snap.id)
      this.set(t, { phase: 'done', speed: 0, finishedAt: this.now() })
    } catch (e) {
      if (t.abort.signal.aborted) return this.discard(t)
      // 令牌没换成（连不上服务器）时是 401：登录真没了的话，会话停止时会整个清掉
      if (isTransient(e) || (e instanceof ApiError && e.status === 401)) return this.set(t, { phase: 'interrupted', speed: 0 })
      // 撤回、过期、没有权限的再也下不到；其余（磁盘满、频率限制）留着临时文件，重试时接着下
      if (e instanceof ApiError && (e.status === 404 || e.status === 410)) await this.discard(t)
      if (!t.abort.signal.aborted) this.set(t, { phase: 'failed', speed: 0, error: e, finishedAt: this.now() })
    }
  }

  private async fetchAll(t: Task): Promise<void> {
    const { signal } = t.abort
    const { fileId, path } = t.snap
    for (let restarts = 0; ; restarts++) {
      const { sha256, size } = await this.retry(() => this.api.info(fileId), signal)
      if (t.opened && t.opened !== sha256) await this.discard(t)
      signal.throwIfAborted()
      t.opened = sha256
      let at = await this.sink.open(path, sha256, size)
      signal.throwIfAborted()
      this.set(t, { size, received: at })
      t.samples = [{ t: this.now(), at }]
      let changed = false
      while (at < size) {
        const end = Math.min(at + this.segment, size)
        const from = at
        const data = await this.retry(() => this.api.downloadPart(fileId, from, end, sha256, signal), signal)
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
        if (await this.sink.finish(path, sha256, size)) return
        signal.throwIfAborted()
      }
      await this.discard(t)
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

  private async retry<T>(fn: () => Promise<T>, signal: AbortSignal): Promise<T> {
    let limited = 0
    for (let attempt = 0; ; ) {
      signal.throwIfAborted()
      try {
        return await fn()
      } catch (e) {
        if (e instanceof ApiError && e.status === 429 && limited < RATE_LIMIT_RETRIES) {
          limited++
          await this.sleep(1000, signal)
          continue
        }
        if (!isTransient(e) || attempt >= CHUNK_RETRY_DELAYS.length) throw e
        await this.sleep(CHUNK_RETRY_DELAYS[attempt++]!, signal)
      }
    }
  }
}
