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
  OfflineRejectIDConflict,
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
import { decodeRaw } from './message'

/** 一批最多几条、最多多少字节（服务端一帧上限 1 MB，留出余量）。 */
export const BATCH_ITEMS = 100
export const BATCH_BYTES = 900 * 1024
/** 被限流又没说要等多久时、超时或服务端出错后，隔多久重发这一批。 */
const LIMITED_MS = 1_000
/** 只剩额度用完的发送者时至少隔这么久再交：每次都要把待补传的整份读一遍。 */
const LIMITED_WAIT_MS = 5_000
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
/** 引用的那条编号被占用、或本机没有：连着的时候最多等这么久，等它的发送者或别人来交。 */
const QUOTE_WAIT_MS = 30_000
/** 断开过的，重新连上后至少再等这么久：断线要过一阵才发现、电脑睡过时，剩下的时间已经白白过去了。 */
const QUOTE_LEFT_MS = 10_000
/** 引用了同一批里某条的放到下一批，一串引用最多这样分这么多层，再深的和被引用的同一批交：不会变成一批一条。 */
const MAX_QUOTE_DEPTH = 10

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
  /** 换过编号的（p2p.resign）按原来的内容和时间重新签名；换过设备编号、签不了的返回 undefined。 */
  sign?: (msg: StoredMessage) => Promise<{ raw: string; sig: string } | undefined>
  /** 服务端不给存档（过了保留期的直接删掉，不算）。 */
  onRejected?: (msg: StoredMessage) => void
  onChange: () => void
}

/** 编号是发送的终端自己起的，不同会话里可能一样：都按“会话 + 编号”记。 */
const keyOf = (m: StoredMessage, id = m.id): string => `${m.conv_id}:${id}`

/** 不足 1 毫秒的进上去：早醒一点会以为还没到时候，又多等一轮。 */
const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, Math.ceil(ms)))

interface Quote {
  msg_id: string
  sender_id?: number
}
const quoteOf = (content: unknown): Quote | undefined => (content as { quote?: Quote } | undefined)?.quote

/** 一条消息引用了谁的“会话:编号”。 */
type QuotedBy = (m: StoredMessage) => string | undefined

/** 被引用的放到引用它的前面：发送者的时钟快很多时，回复的时间反而早。走过的不再走，互相引用、成环的也走得完。 */
function quotedFirst(todo: StoredMessage[], quotedBy: QuotedBy): StoredMessage[] {
  const left = new Map(todo.map((m) => [keyOf(m), m]))
  return todo.flatMap((m) => {
    const chain: StoredMessage[] = []
    for (let at: StoredMessage | undefined = m; at && left.delete(keyOf(at)); at = left.get(quotedBy(at) ?? '')) chain.push(at)
    return chain.reverse()
  })
}

/** 被限过的发送者的消息放到最后；引用了它们的跟在后面，服务端才找得到被引用的。 */
function limitedLast(todo: StoredMessage[], limited: Map<number, number>, quotedBy: QuotedBy): StoredMessage[] {
  if (!limited.size) return todo
  const late = new Set<string>()
  for (const m of todo) if (limited.has(m.sender_id ?? 0) || late.has(quotedBy(m) ?? '')) late.add(keyOf(m))
  return [...todo.filter((m) => !late.has(keyOf(m))), ...todo.filter((m) => late.has(keyOf(m)))]
}

/** 编号被占用；说已经有了、却在别的会话里的也是，不是同一条。 */
const idTaken = (m: StoredMessage, r: OfflineSyncResult): boolean =>
  r.reason === OfflineRejectIDConflict || (r.result !== OfflineResultRejected && r.conv_id !== undefined && r.conv_id !== m.conv_id)

// 这个文件里算等多久、什么时候再试，都用 performance.now()：系统对时改了时钟不受影响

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
  private reporting?: Promise<void>
  private reportAgain = false
  /** 下一次重试（文件没传上去、服务端出错）的时间。被叫醒、等到时候的不算重试，不改它。 */
  private againAt = 0
  /** 引用的那条编号被占用、或本机没有，在等的：“会话:编号” → 等到什么时候、引用的是哪条。 */
  private readonly waits = new Map<string, { until: number; quoted: string }>()
  /** 从什么时候起断着：下一次补传时把这段时间补给在等的，只算连着的时间。 */
  private stoppedAt: number | undefined
  /** 在等的有等到了的；wake 叫醒正在跑的那一次。 */
  private woken = false
  private wake?: () => void

  constructor(private readonly opts: ResyncOptions) {}

  /** 断线或退出登录：停下，没结果的下次重传。 */
  stop(): void {
    this.round += 1
    this.running = false
    this.progress = undefined
    this.stoppedAt ??= performance.now()
    if (this.soonTimer) clearTimeout(this.soonTimer)
    this.soonTimer = undefined
    if (this.againTimer) clearTimeout(this.againTimer)
    this.againTimer = undefined
    this.againMs = AGAIN_MS
    this.againAt = 0
  }

  /** 在线时又存下直连消息（对方还没恢复、发到一半恢复了）：稍等一下在后台补传。 */
  soon(): void {
    this.soonTimer ??= setTimeout(() => {
      this.soonTimer = undefined
      if (this.running) this.soon()
      else void this.run()
    }, SOON_MS)
  }

  /** 有一条直连消息存档了，或发送者换好了编号（ids 是它现在的和以前的编号）：是在等的那条、或它引用的，就接着交。 */
  joined(convId: number, ids: Array<string | undefined>): void {
    const keys = new Set(ids.map((id) => `${convId}:${id}`))
    if (![...this.waits].some(([key, w]) => keys.has(key) || keys.has(w.quoted))) return
    this.woken = true
    this.wake?.()
    this.soon()
  }

  async run(): Promise<void> {
    const { client, sync } = this.opts
    if (this.running || !isConnected(client.state)) return
    const round = ++this.round
    this.running = true
    if (this.stoppedAt !== undefined) {
      const now = performance.now()
      for (const w of this.waits.values()) w.until = Math.max(w.until + now - this.stoppedAt, now + QUOTE_LEFT_MS)
    }
    this.stoppedAt = undefined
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
    if (!left) {
      this.againMs = AGAIN_MS
      this.againAt = 0
    } else {
      // 在等的到时候就交，不等加倍以后的间隔；过了时候还没交成的不算，免得一直空跑
      const now = performance.now()
      const due = [...this.waits.values()].filter((w) => w.until > now).map((w) => w.until)
      if (now >= this.againAt) {
        this.againAt = now + this.againMs
        this.againMs = Math.min(this.againMs * 2, AGAIN_MAX_MS)
      }
      this.againTimer = setTimeout(() => void this.run(), Math.min(this.againAt, ...due) - now + 1)
    }
  }

  private check(round: number): void {
    if (round !== this.round || !isConnected(this.opts.client.state)) throw new Stopped()
  }

  private async submitAll(round: number): Promise<void> {
    const { sync } = this.opts
    // 先拉一次：别人已经补传过的，本机不用再交
    const pending = await sync.store.listPending()
    const keys = new Set(pending.map((m) => keyOf(m)))
    for (const key of this.waits.keys()) if (!keys.has(key)) this.waits.delete(key)
    const convs = new Set(pending.map((m) => m.conv_id))
    for (const id of convs) await this.pull(round, id)
    // 降级时看过、别人已经补传的：马上报，免得未读和 @ 标记一直亮到全部传完
    await this.reportRead()
    /** 交过、有结果的：补传期间又收到的消息会接着交，已有结果的不重复交。 */
    const finished = new Set<string>()
    /** 文件这一次没传上去的、引用的那条在等发送者换编号的，和引用了它们的：留到下次一起交。 */
    const postponed = new Set<string>()
    /** 上面两样里因为等引用的那条才不交的，和引用了它们的：等到了、到时候了，这一次就接着交。 */
    const waiting = new Set<string>()
    /** 传到一半先去交消息的文件：回来接着等，不重新传。 */
    const going = new Map<string, Promise<number | undefined | null>>()
    const noFile = new Set<string>()
    const files = new Map<string, number | undefined>()
    /** 额度用完的发送者 → 等到什么时候。等过的留在表里，以后都排在最后，不耽误别人的。 */
    const limited = new Map<number, number>()
    /** 签名原文里的引用：本机没有被引用的那条时，content 里没有引用。每条原文只解一次。 */
    const signed = new Map<string, Quote | undefined>()
    const quoteIn = (m: StoredMessage): Quote | undefined => {
      const shown = quoteOf(m.content)
      if (shown) return shown
      if (!signed.has(keyOf(m))) signed.set(keyOf(m), quoteOf(decodeRaw(m.p2p?.raw)?.content))
      return signed.get(keyOf(m))
    }
    const quotedBy: QuotedBy = (m) => {
      const id = quoteIn(m)?.msg_id
      return id && keyOf(m, id)
    }
    /** 会话 → 发送者换编号以前的 → 现在的，用到时读一遍会话。 */
    const renewed = new Map<number, Map<string, string>>()
    /** 交过的各条，在一串引用里是第几层。 */
    const depth = new Map<string, number>()
    for (;;) {
      if (this.woken || this.waitLeft(waiting) <= 0) {
        for (const key of waiting) for (const set of [finished, postponed]) set.delete(key)
        waiting.clear()
      }
      this.woken = false
      const todo = (await sync.store.listPending()).filter((m) => m.p2p?.raw && m.p2p.sig && !finished.has(keyOf(m)))
      this.check(round)
      if (!todo.length) return
      const resigning = todo.filter((m) => m.p2p?.resign)
      if (resigning.length) {
        for (const m of resigning) {
          // 换编号以前传过的文件不用再传；那时没传上去的，这一次还是不交
          const [key, was] = [keyOf(m), keyOf(m, m.p2p!.was ?? '')]
          if (files.has(was)) files.set(key, files.get(was))
          else if (going.has(was)) going.set(key, going.get(was)!)
          if (noFile.has(was)) noFile.add(key)
          if (postponed.has(was)) postponed.add(key)
          if (postponed.has(key) || !(await this.resign(m))) finished.add(key)
          this.check(round)
        }
        continue
      }
      const left = todo.filter((m) => m.p2p?.path && !files.has(keyOf(m))).length
      this.progress = { messages: finished.size + todo.length, files: files.size + left, done: finished.size - waiting.size + files.size }
      this.opts.onChange()

      const batch: OfflineSyncItem[] = []
      let bytes = 0
      /** 和 batch 的顺序一样：结果按位置对应。 */
      const sent: StoredMessage[] = []
      // 要先传文件的，和引用了它们的（先交的话服务端找不到被引用的消息；别人已经交过、有了序号的不用等）：等没有别的可交了再传文件
      const held = new Set<string>()
      /** 这一批里的：引用了它们的等下一批，它们的编号可能被占用，要换了编号再引用。 */
      const sending = new Set<string>()
      let requoted = false
      const now = performance.now()
      for (const m of limitedLast(quotedFirst(todo, quotedBy), limited, quotedBy)) {
        const key = keyOf(m)
        const quoted = quotedBy(m)
        if (quoted && postponed.has(quoted)) {
          if (waiting.has(quoted)) waiting.add(key)
          this.waits.delete(key) // 以前自己等过的，改成跟着被引用的那条等，自己的时间不算了
          postponed.add(key)
          finished.add(key)
          continue
        }
        const next = !!quoted && sending.has(quoted) && (depth.get(quoted) ?? 0) < MAX_QUOTE_DEPTH
        if ((limited.get(m.sender_id ?? 0) ?? 0) > now || (m.p2p?.path && !files.has(key)) || (quoted && held.has(quoted)) || next) {
          if (m.seq === undefined) held.add(key)
          continue
        }
        const size = m.p2p!.raw!.length + m.p2p!.sig!.length + 64
        if (batch.length === BATCH_ITEMS || (batch.length && bytes + size > BATCH_BYTES)) break
        const quote = quoted && m.seq === undefined ? await this.checkQuote(m, quoteIn(m)!, renewed) : 'ok'
        this.check(round)
        if (quote === 'wait') {
          waiting.add(key)
          postponed.add(key)
          finished.add(key)
          continue
        }
        if (quote === 'changed') {
          held.add(key)
          requoted = true
          continue
        }
        const fileId = noFile.has(key) ? undefined : files.get(key)
        batch.push({ raw: m.p2p!.raw!, sig: m.p2p!.sig!, ...(fileId ? { file_id: fileId } : {}) })
        bytes += size
        sent.push(m)
        if (m.seq === undefined) sending.add(key)
        depth.set(key, quoted && depth.has(quoted) ? depth.get(quoted)! + 1 : 0)
      }

      if (!batch.length) {
        if (requoted) continue // 先重新签名
        const upload = todo.filter((m) => m.p2p?.path && !files.has(keyOf(m)))
        if (upload.length) await this.uploadSome(round, upload, files, finished, postponed, waiting, going)
        else {
          // 只剩要等的发送者的，和引用了它们的。没有本人的就先回到在线，剩下的在后台补；本人的还没存完要看得到
          if (!limited.has(sync.myId) || !todo.some((m) => m.sender_id === sync.myId)) {
            this.progress = undefined
            this.opts.onChange()
            this.opts.client.resyncDone()
          }
          await this.orWoken(sleep(Math.max(LIMITED_WAIT_MS, Math.min(...[...limited.values()].filter((t) => t > now)) - now)), waiting)
          this.check(round)
        }
        continue
      }
      const response = await this.submit(round, batch, limited)
      if (!response) {
        // 排在前面的可能已经入库：拉回来就不用再交，看过的马上报已读，不等被限的
        for (const id of new Set(sent.map((m) => m.conv_id))) await this.pull(round, id)
        const before = finished.size
        for (const m of sent) if ((await sync.store.getMessage(m.conv_id, m.id))?.p2p?.state !== 'pending') finished.add(keyOf(m))
        if (finished.size > before) await this.reportRead()
        continue
      }
      const settled: Array<[StoredMessage, OfflineSyncResult]> = []
      for (const [i, m] of sent.entries()) {
        const [r, key] = [response.results[i], keyOf(m)]
        if (r?.result === OfflineResultRejected && r.reason === OfflineRejectFileMismatch && !noFile.has(key)) {
          noFile.add(key) // 文件对不上：不带文件再交一次，至少把消息存下来
          continue
        }
        finished.add(key)
        if (!r) continue // 响应里漏了的条目不再重试，免得一直循环
        settled.push([m, r])
        this.step()
      }
      for (const id of new Set(settled.filter(([, r]) => r.result !== OfflineResultRejected).map(([m]) => m.conv_id))) await this.pull(round, id)
      // 编号被占用的按会话一次处理，不用每条都读一遍整个会话
      const taken = new Map<number, StoredMessage[]>()
      for (const [m, r] of settled) if (idTaken(m, r)) taken.set(m.conv_id, [...(taken.get(m.conv_id) ?? []), m])
      for (const [convId, list] of taken) {
        await sync.idTaken(convId, list.map((m) => m.id))
        for (const m of list) this.opts.onRejected?.(m)
      }
      for (const [m, r] of settled) if (!idTaken(m, r)) await this.settle(m, r, files.get(keyOf(m)))
      await this.reportRead()
    }
  }

  /**
   * 引用的那条编号被占用时不能照着交，服务端会去掉引用。本机发的，等那条的发送者换好编号，改成引用新的再签名（changed）；
   * 别人发的只有他自己能重新签名，等他来交。别人发的、引用的那条本机没有，服务端可能也还没有，等有的人来交；
   * 引用的是早就存了档、只是本机没拉到的旧消息时也会等，分不出来。
   * 等得太久的照原样交，不带引用总比不存档好。
   */
  private async checkQuote(m: StoredMessage, quote: Quote, renewed: Map<number, Map<string, string>>): Promise<'ok' | 'changed' | 'wait'> {
    const { sync } = this.opts
    const mine = m.sender_id === sync.myId && !m.p2p?.received_at
    const known = await sync.store.getMessage(m.conv_id, quote.msg_id)
    const other = known && quote.sender_id !== undefined && known.sender_id !== quote.sender_id
    let to = sync.replacedBy(m.conv_id, quote.msg_id)
    // 新编号到了以后重启过、退出过登录：本机库里还记着原来的编号
    if (!to && mine && (!known || other)) {
      let table = renewed.get(m.conv_id)
      if (!table) {
        const list = await sync.store.listMessages(m.conv_id)
        table = new Map(list.flatMap((x) => (x.p2p?.was && x.seq !== undefined && !x.recalled ? [[x.p2p.was, x.id] as const] : [])))
        renewed.set(m.conv_id, table)
      }
      to = table.get(quote.msg_id)
    }
    if (to && mine) {
      await sync.patchMessage(m.conv_id, m.id, (now) => (now.p2p ? { ...now, content: { ...(now.content as object), quote: { ...quote, msg_id: to } }, p2p: { ...now.p2p, resign: true } } : undefined))
      return 'changed'
    }
    // 本机发的那条换了编号，别人的回复签的还是原来的
    const behind = !mine && quoteOf(decodeRaw(m.p2p?.raw)?.content)?.msg_id !== quote.msg_id
    const taken = known?.p2p?.state === 'rejected' && known.p2p.reason === OfflineRejectIDConflict
    if (!to && !behind && !other && !taken && (known || mine)) return 'ok'
    const until = this.waits.get(keyOf(m))?.until ?? performance.now() + QUOTE_WAIT_MS
    this.waits.set(keyOf(m), { until, quoted: keyOf(m, quote.msg_id) })
    return performance.now() < until ? 'wait' : 'ok'
  }

  /** 这几条里最早到时候的还有多久。 */
  private waitLeft(waiting: Set<string>): number {
    return Math.min(...[...waiting].map((key) => this.waits.get(key)?.until ?? Infinity)) - performance.now()
  }

  /** 等 work 做完；在等的里有等到了、到时候的，就先返回 undefined，work 照常做下去。 */
  private async orWoken<T>(work: Promise<T>, waiting: Set<string>): Promise<{ done: T } | undefined> {
    if (!waiting.size) return { done: await work }
    if (this.woken) return undefined
    let wake!: () => void
    const woken = new Promise<undefined>((resolve) => (wake = () => resolve(undefined)))
    this.wake = wake
    const left = this.waitLeft(waiting)
    const timer = left < Infinity ? setTimeout(wake, left + 1) : undefined
    const result = await Promise.race([work.then((done) => ({ done })), woken])
    clearTimeout(timer)
    if (this.wake === wake) this.wake = undefined // 断开又连上以后，可能已经是下一次的了
    return result
  }

  /**
   * 逐个上传文件，至少传一个；没传上去的这一次不交，留到下次，引用了它的也等（服务端已经有的不用等）。
   * 传到一半，在等引用的有可以交的了，就先回去交，这个文件留在 going 里接着传。
   */
  private async uploadSome(
    round: number,
    todo: StoredMessage[],
    files: Map<string, number | undefined>,
    finished: Set<string>,
    postponed: Set<string>,
    waiting: Set<string>,
    going: Map<string, Promise<number | undefined | null>>,
  ): Promise<void> {
    const until = performance.now() + UPLOAD_MS
    for (const m of todo) {
      const work = going.get(keyOf(m)) ?? Promise.resolve(this.opts.upload?.(m)).catch((e: unknown) => (console.warn('补传文件没有传完，过一会再试', e), null))
      going.set(keyOf(m), work)
      const result = await this.orWoken(work, waiting)
      this.check(round)
      if (!result) return
      const fileId = result.done
      files.set(keyOf(m), fileId ?? undefined)
      this.step()
      if (fileId === null) {
        finished.add(keyOf(m))
        if (m.seq === undefined) postponed.add(keyOf(m))
        this.step()
      }
      if (performance.now() >= until) return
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
          limited.set(sender, performance.now() + wait)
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

  /** 重新签名，返回这一次还能不能交。签不了的：换了编号的标成未能存档，只是换了引用的按原来的交。 */
  private async resign(msg: StoredMessage): Promise<boolean> {
    let signed: { raw: string; sig: string } | undefined
    try {
      signed = await this.opts.sign?.(msg)
    } catch (e) {
      console.warn('换了编号的直连消息签名失败，过一会再试', e)
      return false
    }
    const lost = !signed && decodeRaw(msg.p2p?.raw)?.id !== msg.id
    await this.opts.sync.patchMessage(msg.conv_id, msg.id, (m) =>
      m.p2p ? { ...m, p2p: { ...m.p2p, ...signed, resign: undefined, ...(lost ? { state: 'rejected', reason: OfflineRejectIDConflict } : {}) } } : undefined,
    )
    return !lost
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
      // 别人发来的不会再交，原文用不上了；自己发的留着
      await sync.patchMessage(msg.conv_id, msg.id, (m) =>
        m.p2p ? { ...m, p2p: { ...m.p2p, state: 'rejected', reason: r.reason, ...(m.p2p.received_at ? { raw: undefined, sig: undefined } : {}) } } : undefined,
      )
      this.opts.onRejected?.(msg)
    }
  }

  /**
   * 上报降级期间看过的消息：从原来的已读位置往后数，遇到第一条没看过的就停，
   * 不会把别人刚补传、本人没看过的消息标成已读。报成了才忘掉，断线时没报成的下次上线再报。
   * 同时只跑一个，正在跑时再来的合并成跑完以后的一遍。
   */
  reportRead(): Promise<void> {
    this.reportAgain = true
    return (this.reporting ??= this.reportAll())
  }

  private async reportAll(): Promise<void> {
    try {
      while (this.reportAgain) {
        this.reportAgain = false
        await this.reportOnce()
      }
    } finally {
      this.reporting = undefined
    }
  }

  private async reportOnce(): Promise<void> {
    const { sync, viewed } = this.opts
    const left = new Set((await sync.store.listPending()).map((m) => m.conv_id))
    for (const [convId, seen] of viewed) {
      const read = (await sync.store.getReadSeq(convId)) ?? 0
      const list = await sync.listMessages(convId)
      const bySeq = new Map(list.flatMap((m) => (m.seq === undefined ? [] : [[m.seq, m] as const])))
      let upTo = read
      for (let m = bySeq.get(read + 1); m && (seen.has(m.id) || m.sender_kind === 'system' || m.sender_id === sync.myId); m = bySeq.get(upTo + 1)) upTo += 1
      if (upTo > read && !(await sync.markReadNow(convId, upTo))) continue
      // 还有没补成的、看过的里有还没取回序号的：等它们有了序号再往后报。不给存档的不会有序号，不等
      if (left.has(convId) || list.some((m) => m.seq === undefined && m.p2p?.state !== 'rejected' && seen.has(m.id))) continue
      // 只忘掉这一遍读到的：等响应时又并过来的留着，下一遍再报。本机已经删掉的也忘掉
      for (const m of list) seen.delete(m.id)
      if (seen.size) for (const id of await sync.gone(convId, [...seen])) seen.delete(id)
      if (!viewed.get(convId)?.size) viewed.delete(convId)
      await this.opts.saveViewed()
    }
  }
}
