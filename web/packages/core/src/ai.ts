/**
 * AI 任务的客户端状态（docs/api/http/ai.md「ai.delta」「客户端处理」）和模型来源的写法。不依赖 Vue。
 *
 * - 按 task_id 记，按 chunk_no 拼接文字；序号不连续（中途才上线、丢了几段）或断线重连后，取一次任务的全部文字补齐；
 * - 写入会话的任务，结束后由正式消息接替（界面按 msg_id 换掉），这里留着最近的几个；
 * - 任务已经查不到（服务端重启、过了保留时间）：说明生成中断了。
 */
import type { AIDelta, AIMessageMeta, AIModelUsed, AIReplyTo, AITask, AITaskResult, AITaskStarted } from '@im/protocol'
import type { AiApi } from './ai-api'
import { ApiError } from './rest'

export type AiTaskState = 'queued' | 'streaming' | 'done' | 'stopped' | 'error'

export interface AiTask {
  readonly id: string
  readonly feature: string
  readonly action?: string
  readonly convId?: number
  readonly replyTo?: AIReplyTo
  /** 问文件库时指定的空间，空的是全部有权限的；没有的是还不知道：不是本机发起的、刷新以前发起的，取一次任务才有。 */
  readonly spaceIds?: number[]
  /** 回答写入会话后的消息 ID；不写入会话的任务、还在排队的没有。 */
  readonly msgId?: string
  readonly state: AiTaskState
  /** 排队位置，1 表示下一个。 */
  readonly queuePos?: number
  readonly text: string
  readonly model?: AIModelUsed
  readonly err?: { code: string; msg: string }
  /** 不写入会话的任务的完整结果。 */
  readonly result?: AITaskResult
  /** 本机第一次见到它的时间。 */
  readonly since: number
}

/** 额度是哪个任务的：群里 @AI 助手的算提问人的。 */
export type QuotaTask = Pick<AiTask, 'feature' | 'convId' | 'replyTo'>

interface Entry {
  task: AiTask
  chunkNo: number
  /** 收到过开始帧，或取过一次：提问、模型都有了。 */
  known: boolean
  /** 前面还缺着的片段。 */
  ahead: Map<number, string>
  fetching: boolean
  /** 没取到，等重试或重连；这时新来的片段不再引起请求。 */
  stale: boolean
  /** 连着几次没取到。 */
  tries: number
  timer?: ReturnType<typeof setTimeout>
  /** 最近一次有消息的时间。 */
  heard: number
}

/** 结束了的任务最多留几个：正式消息到了就不再显示，出错、停下的提示要留着。 */
const KEEP_ENDED = 30
/** 没取到时隔多久再取，逐次加长；接口给了 Retry-After 的至少等那么久。 */
const RETRY_MS = [3000, 6000, 12_000, 30_000]
/** 这么久没有新的片段就去问一次：结束帧可能丢了；群里出错只告诉提问人，别人要靠问才知道已经停了。 */
const SILENT_MS = 30_000

export function aiEnded(task: Pick<AiTask, 'state'>): boolean {
  return task.state === 'done' || task.state === 'stopped' || task.state === 'error'
}

export class AiTasks {
  private readonly api: Pick<AiApi, 'task' | 'stop'>
  private readonly entries = new Map<string, Entry>()
  /** 提问撤回了的任务：后面的帧不再理。 */
  private readonly recalled = new Set<string>()
  private readonly listeners = new Set<() => void>()
  private readonly quotaListeners = new Set<(pct: number, task: QuotaTask) => void>()
  /** 现在连不连得上服务器：连不上时不取，等重连后的 resync。 */
  private readonly online: () => boolean
  private watchdog: ReturnType<typeof setInterval> | undefined
  /** 换账号后，路上的请求回来不再写进来。 */
  private gen = 0

  constructor(api: Pick<AiApi, 'task' | 'stop'>, online: () => boolean = () => true) {
    this.api = api
    this.online = online
  }

  /** 按出现的先后。 */
  list(): AiTask[] {
    return [...this.entries.values()].map((e) => e.task)
  }

  get(id: string): AiTask | undefined {
    return this.entries.get(id)?.task
  }

  onChange(cb: () => void): () => void {
    this.listeners.add(cb)
    return () => this.listeners.delete(cb)
  }

  /** 结束帧带来的今日额度百分比，是提问人的：群里别人的提问也会推来，由调用方按任务判断要不要用。 */
  onQuota(cb: (usedPct: number, task: QuotaTask) => void): () => void {
    this.quotaListeners.add(cb)
    return () => this.quotaListeners.delete(cb)
  }

  /** 刚经接口发起的任务：第一帧到之前就显示出来。重发的提问返回的是原来的任务，可能已经结束。 */
  track(started: AITaskStarted, from: Pick<AiTask, 'feature' | 'action' | 'convId' | 'replyTo' | 'spaceIds'>): void {
    const info = from.feature === 'kb' ? { ...from, spaceIds: from.spaceIds ?? [] } : from
    if (this.recalled.has(started.task_id)) return
    const e = this.entries.get(started.task_id)
    if (e) {
      // 帧先到了：里面没有指定的空间，补上，没生成成时重新生成要用
      if (info.spaceIds) this.patch(e, { spaceIds: info.spaceIds })
      return this.changed()
    }
    // 已经答完、停下的等正式消息；过了保留时间的没有编号
    if (!started.task_id || started.state === 'done' || started.state === 'stopped') return
    const added = this.add({ ...info, id: started.task_id, state: started.state === 'streaming' ? 'streaming' : 'queued', queuePos: started.queue_pos, text: '' })
    if (started.state === 'error') void this.refetch(added) // 原因要取一次才知道
    this.changed()
  }

  /** 收到一帧 ai.delta。 */
  push(d: AIDelta): void {
    let e = this.entries.get(d.task_id)
    if (d.quota_used_pct !== undefined) {
      const task = { feature: d.feature, convId: d.conv_id, replyTo: d.reply_to ?? e?.task.replyTo }
      for (const cb of [...this.quotaListeners]) cb(d.quota_used_pct, task)
    }
    if (this.recalled.has(d.task_id)) return
    if (!e) {
      // 没见过又已经结束了：正式消息会来，只有出错的要说明，不写入会话的要结果
      if ((d.state === 'done' || d.state === 'stopped') && !d.result) return
      e = this.add({ id: d.task_id, feature: d.feature, action: d.action, convId: d.conv_id, state: 'queued', text: '' })
    } else if (aiEnded(e.task)) return
    e.heard = Date.now()
    this.patch(e, {
      state: d.state as AiTaskState,
      queuePos: d.queue_pos,
      ...(d.reply_to && { replyTo: d.reply_to }),
      ...(d.msg_id && { msgId: d.msg_id }),
      ...(d.model && { model: d.model }),
      ...(d.err && { err: { code: d.err.code, msg: d.err.msg } }),
      ...(d.result && { result: d.result, text: d.result.text }),
    })
    if (d.state === 'streaming' && d.text) {
      if (d.chunk_no > e.chunkNo) e.ahead.set(d.chunk_no, d.text)
      this.join(e)
    }
    if (d.state === 'streaming' && d.chunk_no === 0) e.known = true
    // 中途才看到的，开始帧里的提问、模型也没有
    if (d.state === 'streaming' && (e.ahead.size || !e.known) && !e.stale) void this.refetch(e)
    if (aiEnded(e.task)) this.prune()
    this.changed()
  }

  /** 重连后：还没结束的都重新取一次。 */
  resync(): void {
    for (const e of [...this.entries.values()]) {
      clearTimeout(e.timer)
      e.timer = undefined
      e.tries = 0
      if (!aiEnded(e.task)) void this.refetch(e)
    }
  }

  /** 停止生成；没停成时抛错。 */
  async stop(id: string): Promise<void> {
    const gen = this.gen
    const res = await this.api.stop(id)
    const e = this.entries.get(id)
    if (gen !== this.gen || !e) return
    this.merge(e, res)
    this.changed()
  }

  /** 问文件库时指定的空间；ai.delta 里没有，不知道的取一次。没有返回的：任务已经查不到，或服务端也不知道。没取到时抛错。 */
  async spacesOf(id: string): Promise<number[] | undefined> {
    const e = this.entries.get(id)
    if (!e || e.task.spaceIds) return e?.task.spaceIds
    const gen = this.gen
    try {
      const res = await this.api.task(id)
      if (gen === this.gen && this.entries.get(id) === e) {
        this.merge(e, res)
        this.changed()
      }
      return res.space_ids
    } catch (err) {
      if (err instanceof ApiError && err.code === 'not_found') return undefined
      throw err
    }
  }

  /** 不再需要的任务（关掉总结、换了一次写作）。 */
  drop(id: string): void {
    if (this.entries.delete(id)) this.changed()
  }

  /** 提问撤回了：任务会停下，不会再有正式消息，生成到一半的收掉。 */
  dropAsked(msgId: string): void {
    for (const { task } of [...this.entries.values()]) {
      if (task.replyTo?.msg_id !== msgId) continue
      this.recalled.add(task.id)
      this.drop(task.id)
    }
  }

  clear(): void {
    this.gen += 1
    this.recalled.clear()
    for (const e of this.entries.values()) clearTimeout(e.timer)
    this.entries.clear()
    this.changed()
  }

  private add(fields: Omit<AiTask, 'since'>): Entry {
    const now = Date.now()
    const task = { ...fields, since: now }
    const e: Entry = { task, heard: now, chunkNo: 0, known: false, ahead: new Map(), fetching: false, stale: false, tries: 0 }
    this.entries.set(task.id, e)
    this.watchdog ??= setInterval(() => this.checkSilent(), SILENT_MS / 2)
    return e
  }

  private patch(e: Entry, fields: Partial<AiTask>): void {
    e.task = { ...e.task, ...fields }
  }

  /** 把接得上的片段接到后面。 */
  private join(e: Entry): void {
    let text = e.task.text
    for (let next = e.ahead.get(e.chunkNo + 1); next !== undefined; next = e.ahead.get(e.chunkNo + 1)) {
      text += next
      e.chunkNo += 1
      e.ahead.delete(e.chunkNo)
    }
    if (text !== e.task.text) this.patch(e, { text })
  }

  private async refetch(e: Entry): Promise<void> {
    if (e.fetching) return
    if (!this.online()) {
      e.stale = true
      return
    }
    const gen = this.gen
    const here = () => gen === this.gen && this.entries.get(e.task.id) === e
    e.fetching = true
    e.stale = false
    try {
      const res = await this.api.task(e.task.id)
      if (!here()) return
      e.tries = 0
      this.merge(e, res)
    } catch (err) {
      if (!here() || aiEnded(e.task)) return
      if (err instanceof ApiError && err.code === 'not_found') this.patch(e, { state: 'error', err: { code: 'not_found', msg: '生成中断，请重试' } })
      else this.retryLater(e, err instanceof ApiError ? Number(err.details.retry_after) || 0 : 0)
    } finally {
      e.fetching = false
      if (here()) {
        this.changed()
        // 取的同时又丢了几段
        if (e.ahead.size && !e.stale && !aiEnded(e.task)) this.retryLater(e)
      }
    }
  }

  private checkSilent(): void {
    const live = [...this.entries.values()].filter((e) => !aiEnded(e.task))
    for (const e of live) if (Date.now() - e.heard >= SILENT_MS && !e.stale) void this.refetch(e)
    if (live.length) return
    clearInterval(this.watchdog)
    this.watchdog = undefined
  }

  private retryLater(e: Entry, waitSeconds = 0): void {
    const wait = Math.max(RETRY_MS[Math.min(e.tries, RETRY_MS.length - 1)]!, waitSeconds * 1000)
    e.stale = true
    e.tries += 1
    clearTimeout(e.timer)
    e.timer = setTimeout(() => {
      e.timer = undefined
      if (this.entries.get(e.task.id) === e && !aiEnded(e.task)) void this.refetch(e)
    }, wait)
  }

  /** 接口给的任务状态。请求回来时可能又收到了几帧，不能退回去。 */
  private merge(e: Entry, res: AITask): void {
    e.known = true
    e.heard = Date.now()
    const ended = aiEnded(e.task)
    const state = res.state as AiTaskState
    this.patch(e, {
      replyTo: res.reply_to ?? e.task.replyTo,
      msgId: res.msg_id ?? e.task.msgId,
      model: res.model ?? e.task.model,
      spaceIds: e.task.spaceIds ?? res.space_ids,
      // 已经在生成的不退回排队
      ...(!ended && (state !== 'queued' || e.task.state === 'queued') && { state, queuePos: res.queue_pos }),
      ...(!ended && res.err && { err: { code: res.err.code, msg: res.err.msg } }),
      ...(res.ai && !res.msg_id && !e.task.result && { result: { text: res.text, ai: res.ai } }),
    })
    if (res.chunk_no >= e.chunkNo && !e.task.result) {
      e.chunkNo = res.chunk_no
      this.patch(e, { text: res.text })
    } else if (e.task.result) this.patch(e, { text: e.task.result.text })
    for (const no of [...e.ahead.keys()]) if (no <= e.chunkNo) e.ahead.delete(no)
    this.join(e)
    if (aiEnded(e.task)) this.prune()
  }

  private prune(): void {
    const ended = [...this.entries.values()].filter((e) => aiEnded(e.task))
    for (const e of ended.slice(0, Math.max(0, ended.length - KEEP_ENDED))) this.entries.delete(e.task.id)
  }

  private changed(): void {
    for (const cb of [...this.listeners]) cb()
  }
}

// ---- 显示用 ----

/** 模型来源：“内网平台 · <模型名>”“公网 · <模型名>”，没用上首选、因敏感词改用内网模型的注明。 */
export function aiModelSource(model: AIModelUsed): string {
  return `${model.is_public ? '公网' : '内网平台'} · ${model.name}${model.fallback ? '（备选）' : ''}${model.sensitive_rerouted ? '（内容含敏感信息，已改用内网模型）' : ''}`
}

/** 回答底部的一行：没生成完的说明、参考了什么、“由 AI 生成，仅供参考”、模型来源、检索了哪里。文件库里没找到依据时没有用到模型。 */
export function aiCaption(meta: Pick<AIMessageMeta, 'finish' | 'context_msg_count' | 'kb' | 'forwarded'> & { model?: AIModelUsed }): string {
  // 转发出去的不写：看的人有权限的空间不是这几个
  const spaces = meta.kb && !meta.kb.file_id && !meta.forwarded ? `检索范围：${meta.kb.space_ids?.length ? '指定' : '你有权限'}的 ${meta.kb.space_count} 个空间` : ''
  return [
    meta.finish === 'stopped' ? '已停止生成' : meta.finish === 'error' ? '生成中断' : '',
    // 转发出去的不写：“本群”是原来的群
    meta.context_msg_count && !meta.forwarded ? `参考了本群最近 ${meta.context_msg_count} 条消息` : '',
    '由 AI 生成，仅供参考',
    meta.model?.name ? aiModelSource(meta.model) : '',
    spaces,
  ].filter(Boolean).join(' · ')
}
