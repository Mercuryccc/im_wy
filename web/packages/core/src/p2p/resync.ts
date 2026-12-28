/**
 * 恢复后的补传（docs/design/降级状态机.md §8）：把没补传的消息按时间顺序交给服务端，结果以服务端的为准。
 *
 * 本机已收到的别人的消息也要补传：发送者可能一直不上线。同一条由谁交、交几次都没关系，服务端按消息 ID 去重。
 * 不直接拿响应里的 seq 改本地消息，而是随后从本地最大序号补拉：别人补传的消息在同一段序号里，一起拿到才不会留缺口。
 */
import {
  CodeCAP2PNotAllowed,
  CodeInvalidRequest,
  CodeRateLimited,
  OfflineRejectFileMismatch,
  OfflineRejectRetentionExpired,
  OfflineResultRejected,
  type OfflineSyncItem,
  type OfflineSyncResponse,
  type OfflineSyncResult,
} from '@im/protocol'
import { isConnected, type ImClient } from '../client'
import type { StoredMessage } from '../store-adapter'
import type { SyncEngine } from '../sync'
import { WsRequestError } from '../ws'

/** 一批最多几条、最多多少字节（服务端一帧上限 1 MB，留出余量）。 */
export const BATCH_ITEMS = 100
export const BATCH_BYTES = 900 * 1024
/** 被限流又没说要等多久时、超时或服务端出错后，隔多久重发这一批。 */
const LIMITED_MS = 1_000
const RETRY_MS = 5_000
/** 同一批连着失败这么多次就先结束，下次上线再补；被限流不算失败，按服务端说的时间等。 */
const MAX_RETRIES = 5
/** 连着上传文件这么久就先交一批，已经传好的不用等后面的。 */
const UPLOAD_MS = 2_000
/** 在线时收到直连消息：等一小会，几条一起补传。 */
const SOON_MS = 1_000
/** 还连着、但有的没补成（文件传到一半断了、服务端出错）：隔这么久再补一次，每次加倍，最多 10 分钟。 */
const AGAIN_MS = 30_000
const AGAIN_MAX_MS = 10 * 60_000

export interface ResyncProgress {
  messages: number
  files: number
  /** 已完成的项数，和总数 messages + files 比。 */
  done: number
}

export interface ResyncOptions {
  client: ImClient
  sync: SyncEngine
  /** 降级期间看过的消息：会话 → 消息 ID。 */
  viewed: Map<number, Set<string>>
  /** viewed 有删减：存下来。 */
  saveViewed: () => Promise<void>
  /** 上传这条消息的文件，返回 file_id；本机没有完整内容、或服务端不收这个文件时返回 undefined。断网时抛错。 */
  upload?: (msg: StoredMessage) => Promise<number | undefined>
  /** 服务端不给存档（过了保留期的直接删掉，不算）。 */
  onRejected?: (msg: StoredMessage) => void
  onChange: () => void
}

const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms))

const quotedBy = (m: StoredMessage): string | undefined => (m.content as { quote?: { msg_id: string } } | undefined)?.quote?.msg_id

/** 被限过的发送者的消息放到最后；引用了它们的跟在后面，服务端才找得到被引用的。 */
function limitedLast(todo: StoredMessage[], limited: Map<number, number>): StoredMessage[] {
  if (!limited.size) return todo
  const late = new Set<string>()
  for (const m of todo) if (limited.has(m.sender_id ?? 0) || late.has(quotedBy(m) ?? '')) late.add(m.id)
  return [...todo.filter((m) => !late.has(m.id)), ...todo.filter((m) => late.has(m.id))]
}

/** 这一次补传不再继续（断线、退出登录、服务端不收）。 */
class Stopped extends Error {}

export class Resync {
  /** 有没有没补传的消息：认证成功时据此决定要不要进入“补传中”。 */
  pending = false
  progress: ResyncProgress | undefined
  private round = 0
  private running = false
  private soonTimer?: ReturnType<typeof setTimeout>
  private againTimer?: ReturnType<typeof setTimeout>
  private againMs = AGAIN_MS

  constructor(private readonly opts: ResyncOptions) {}

  /** 断线或退出登录：停下，没结果的下次重传。 */
  stop(): void {
    this.round += 1
    this.running = false
    this.progress = undefined
    if (this.soonTimer) clearTimeout(this.soonTimer)
    this.soonTimer = undefined
    if (this.againTimer) clearTimeout(this.againTimer)
    this.againTimer = undefined
    this.againMs = AGAIN_MS
  }

  /** 在线时又存下直连消息（对方还没恢复、发到一半恢复了）：稍等一下在后台补传。 */
  soon(): void {
    this.soonTimer ??= setTimeout(() => {
      this.soonTimer = undefined
      if (this.running) this.soon()
      else void this.run()
    }, SOON_MS)
  }

  async run(): Promise<void> {
    const { client, sync } = this.opts
    if (this.running || !isConnected(client.state)) return
    const round = ++this.round
    this.running = true
    try {
      await sync.reconcile()
      await this.submitAll(round)
    } catch (e) {
      if (!(e instanceof Stopped)) console.error('补传直连消息失败，过一会再试', e)
    }
    if (round === this.round) await this.reportRead()
    const left = (await sync.store.listPending()).length > 0
    // 中途断开的由下一次上线接着做，这里不能改状态
    if (round !== this.round) return
    this.pending = left
    this.running = false
    this.progress = undefined
    this.opts.onChange()
    client.resyncDone()
    if (this.againTimer) clearTimeout(this.againTimer)
    this.againTimer = undefined
    if (!left) this.againMs = AGAIN_MS
    else {
      this.againTimer = setTimeout(() => void this.run(), this.againMs)
      this.againMs = Math.min(this.againMs * 2, AGAIN_MAX_MS)
    }
  }

  private check(round: number): void {
    if (round !== this.round || !isConnected(this.opts.client.state)) throw new Stopped()
  }

  private async submitAll(round: number): Promise<void> {
    const { sync } = this.opts
    // 先拉一次：别人已经补传过的，本机不用再交
    const convs = new Set((await sync.store.listPending()).map((m) => m.conv_id))
    for (const id of convs) await this.pull(round, id)
    // 降级时看过、别人已经补传的：马上报，免得未读和 @ 标记一直亮到全部传完
    await this.reportRead()
    /** 交过、有结果的：补传期间又收到的消息会接着交，已有结果的不重复交。 */
    const finished = new Set<string>()
    /** 文件这一次没传上去的，和引用了它们的：留到下次一起交。 */
    const postponed = new Set<string>()
    const noFile = new Set<string>()
    const files = new Map<string, number | undefined>()
    /** 额度用完的发送者 → 等到什么时候。等过的留在表里，以后都排在最后，不耽误别人的。 */
    const limited = new Map<number, number>()
    for (;;) {
      const todo = (await sync.store.listPending()).filter((m) => m.p2p?.raw && m.p2p.sig && !finished.has(m.id))
      this.check(round)
      if (!todo.length) return
      const left = todo.filter((m) => m.p2p?.path && !files.has(m.id)).length
      this.progress = { messages: finished.size + todo.length, files: files.size + left, done: finished.size + files.size }
      this.opts.onChange()

      const batch: OfflineSyncItem[] = []
      let bytes = 0
      const involved = new Map<string, StoredMessage>()
      // 要先传文件的，和引用了它们的（先交的话服务端找不到被引用的消息；别人已经交过、有了序号的不用等）：等没有别的可交了再传文件
      const held = new Set<string>()
      const now = Date.now()
      for (const m of limitedLast(todo, limited)) {
        const quoted = quotedBy(m)
        if (quoted && postponed.has(quoted)) {
          postponed.add(m.id)
          finished.add(m.id)
          continue
        }
        if ((limited.get(m.sender_id ?? 0) ?? 0) > now || (m.p2p?.path && !files.has(m.id)) || (quoted && held.has(quoted))) {
          if (m.seq === undefined) held.add(m.id)
          continue
        }
        const size = m.p2p!.raw!.length + m.p2p!.sig!.length + 64
        if (batch.length === BATCH_ITEMS || (batch.length && bytes + size > BATCH_BYTES)) break
        const fileId = noFile.has(m.id) ? undefined : files.get(m.id)
        batch.push({ raw: m.p2p!.raw!, sig: m.p2p!.sig!, ...(fileId ? { file_id: fileId } : {}) })
        bytes += size
        involved.set(m.id, m)
      }

      if (!batch.length) {
        const upload = todo.filter((m) => m.p2p?.path && !files.has(m.id))
        if (upload.length) await this.uploadSome(round, upload, files, finished, postponed)
        else {
          // 只剩要等的发送者的，和引用了它们的
          await sleep(Math.min(...[...limited.values()].filter((t) => t > now)) - now)
          this.check(round)
        }
        continue
      }
      const ids = [...involved.keys()]
      const response = await this.submit(round, batch, limited)
      if (!response) {
        // 排在前面的可能已经入库：拉回来就不用再交
        for (const id of new Set([...involved.values()].map((m) => m.conv_id))) await this.pull(round, id)
        const pending = new Set((await sync.store.listPending()).map((m) => m.id))
        for (const id of ids) if (!pending.has(id)) finished.add(id)
        continue
      }
      // 解析不了的条目 id 是空的，按位置对应
      const results = response.results.map((r, i) => (r.id ? r : { ...r, id: ids[i] ?? '' }))
      const settled: OfflineSyncResult[] = []
      for (const r of results) {
        if (!involved.has(r.id)) continue
        if (r.result === OfflineResultRejected && r.reason === OfflineRejectFileMismatch && !noFile.has(r.id)) {
          noFile.add(r.id) // 文件对不上：不带文件再交一次，至少把消息存下来
          continue
        }
        finished.add(r.id)
        settled.push(r)
        this.step()
      }
      // 响应里漏了的条目不再重试，免得一直循环
      const answered = new Set(results.map((r) => r.id))
      for (const id of ids) if (!answered.has(id)) finished.add(id)
      for (const id of new Set([...involved.values()].map((m) => m.conv_id))) {
        if (settled.some((r) => r.result !== OfflineResultRejected && involved.get(r.id)?.conv_id === id)) await this.pull(round, id)
      }
      for (const r of settled) await this.settle(involved.get(r.id)!, r, files.get(r.id))
      await this.reportRead()
    }
  }

  /** 逐个上传文件，至少传一个；没传上去的这一次不交，留到下次，引用了它的也等（服务端已经有的不用等）。 */
  private async uploadSome(round: number, todo: StoredMessage[], files: Map<string, number | undefined>, finished: Set<string>, postponed: Set<string>): Promise<void> {
    const until = Date.now() + UPLOAD_MS
    for (const m of todo) {
      const fileId = await Promise.resolve(this.opts.upload?.(m)).catch((e: unknown) => (console.warn('补传文件没有传完，过一会再试', e), null))
      this.check(round)
      files.set(m.id, fileId ?? undefined)
      this.step()
      if (fileId === null) {
        finished.add(m.id)
        if (m.seq === undefined) postponed.add(m.id)
        this.step()
      }
      if (Date.now() >= until) return
    }
  }

  private step(): void {
    if (this.progress) this.progress = { ...this.progress, done: this.progress.done + 1 }
    this.opts.onChange()
  }

  /** 某个发送者的额度用完时记进 limited，返回 undefined：先交别人的。 */
  private async submit(round: number, items: OfflineSyncItem[], limited: Map<number, number>): Promise<OfflineSyncResponse | undefined> {
    for (let failed = 0; ; ) {
      try {
        return (await this.opts.client.wsRequest('sync.offline', { items })) as OfflineSyncResponse
      } catch (e) {
        this.check(round)
        const { code = '', details } = e instanceof WsRequestError ? e : {}
        const tooFast = code === CodeRateLimited
        if (code === CodeInvalidRequest || code === CodeCAP2PNotAllowed || (!tooFast && ++failed > MAX_RETRIES)) throw e
        const wait = tooFast ? Number(details?.retry_after) * 1000 || LIMITED_MS : RETRY_MS
        const sender = tooFast ? Number(details?.sender_id) : 0
        if (sender) {
          limited.set(sender, Date.now() + wait)
          return undefined
        }
        await sleep(wait)
        this.check(round)
      }
    }
  }

  /** 补拉一个会话；拉不到不影响补传，重连对账后还会再补。 */
  private async pull(round: number, convId: number): Promise<void> {
    await this.opts.sync.catchUp(convId).catch(() => undefined)
    this.check(round)
  }

  private async settle(msg: StoredMessage, r: OfflineSyncResult, fileId: number | undefined): Promise<void> {
    const { sync } = this.opts
    // 给别人先补传的消息补上了文件：服务端不会再推送，在这里换成真正的文件 ID
    const attach = (content: unknown) => {
      const c = content as { file?: { id: number } }
      return r.file_attached && fileId && c?.file ? { ...c, file: { ...c.file, id: fileId } } : content
    }
    if (r.result !== OfflineResultRejected) {
      // 补拉时一般已经换成服务端的内容。没拉到的（序号在本机最近一页之前）只标已存档，不写序号：
      // 往前翻从本机最小的序号取，单独写上一个小的，它到最近一页之间的就永远取不回来。翻到那一页时由历史带上
      await sync.patchMessage(msg.conv_id, msg.id, (m) =>
        m.p2p?.state === 'pending' ? { ...m, content: attach(m.content), hlc: r.hlc ?? m.hlc, p2p: { ...m.p2p, state: 'archived', raw: undefined, sig: undefined, unread: undefined } } : undefined,
      )
    } else if (r.reason === OfflineRejectRetentionExpired) await sync.dropMessage(msg.conv_id, msg.id)
    else {
      await sync.patchMessage(msg.conv_id, msg.id, (m) => (m.p2p ? { ...m, p2p: { ...m.p2p, state: 'rejected', reason: r.reason } } : undefined))
      this.opts.onRejected?.(msg)
    }
  }

  /**
   * 上报降级期间看过的消息：从原来的已读位置往后数，遇到第一条没看过的就停，
   * 不会把别人刚补传、本人没看过的消息标成已读。报成了才忘掉，断线时没报成的下次上线再报。
   */
  async reportRead(): Promise<void> {
    const { sync, viewed } = this.opts
    const left = new Set((await sync.store.listPending()).map((m) => m.conv_id))
    for (const [convId, seen] of viewed) {
      const read = (await sync.store.getReadSeq(convId)) ?? 0
      const list = await sync.listMessages(convId)
      const bySeq = new Map(list.flatMap((m) => (m.seq === undefined ? [] : [[m.seq, m] as const])))
      let upTo = read
      for (let m = bySeq.get(read + 1); m && (seen.has(m.id) || m.sender_kind === 'system' || m.sender_id === sync.myId); m = bySeq.get(upTo + 1)) upTo += 1
      if (upTo > read && !(await sync.markReadNow(convId, upTo))) continue
      // 还有没补成的、看过的里有还没取回序号的：等它们有了序号再往后报
      if (!left.has(convId) && !list.some((m) => m.seq === undefined && seen.has(m.id))) {
        viewed.delete(convId)
        await this.opts.saveViewed()
      }
    }
  }
}
