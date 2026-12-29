/**
 * 同步引擎与发送队列（同步引擎、发送队列与消息状态交付项）。
 *
 * 规则与 docs/api/ws.md、docs/api/messages.md 一致，规则文档在
 * docs/design/同步规则.md（附 JSON 样例，手机端按同样规则实现）。
 *
 * - 登录后 sync.convs 对账；打开会话 conv.watch + sync.msgs 补齐/拉页；
 * - msg.push 按 local_max_seq 判缺口：seq == max+1 追加；> max+1 先缓存并
 *   从 max 补拉；<= max 丢弃（重复推送）；未知会话先取会话详情再加入；
 * - 发送队列：客户端生成 UUIDv7，5 秒无响应同 id 重发，2 分钟标失败可手动
 *   重发；rate_limited 按 retry_after 等待；AI 对话里的提问没被接受就标失败，不占队列；断线暂停、重连并完成对账后按序重发；
 * - 已读：read.mark 同会话 1 秒节流、离开时补报；read.push 的 self 覆盖本地
 *   已读与未读（多端同步）、members 更新成员已读表；
 * - conv_settings 多端同步置顶/免打扰/从列表移除；msg_remind 强提醒
 *   （本人已读则不弹，同一条消息 30 分钟内不重复提醒）；retention 删本地缓存。
 */
import { OfflineRejectIDConflict, type Frame, type MsgQuote, type ReadMarkResponse, type ReadSelf, type SystemContent } from '@im/protocol'
import { compareMessageOrder, HlcClock } from './hlc'
import { uuid7 } from './uuid7'
import { isConnected, type ImClient } from './client'
import { decodeRaw, localContent } from './p2p/message'
import { stickerSizeError } from './media'
import { answersMe } from './present'
import { ApiError } from './rest'
import { WsRequestError } from './ws'
import type {
  AskOptions,
  ConversationPatch,
  MemberRead,
  P2PState,
  StoredConversation,
  StoredMessage,
  SyncStore,
} from './store-adapter'
import { createMemorySyncStore } from './store-adapter'
import { MEMBER_EVENTS, PROFILE_FIELDS, systemEventPatch } from './system-event'

export interface SyncEngineOptions {
  client: ImClient
  /** 打开会话时拉取的消息页大小（默认 200）。 */
  pageSize?: number
  store?: SyncStore
  hlc?: HlcClock
  /** 未消息会话详情时取会话对象（GET /api/v1/convs/{id}），由应用层提供。 */
  fetchConversation?: (convId: number) => Promise<StoredConversation>
  /** 通讯录里的姓名：群公告的修改人在事件里只有 ID。 */
  nameOf?: (userId: number) => string | undefined
  /** 问文件库的提问走这个接口发，返回写进对话的那条提问；同一个消息 ID 重发只写一次。 */
  askKb?: (msg: OutgoingMessage) => Promise<Pick<StoredMessage, 'seq' | 'hlc' | 'created_at' | 'content'>>
  /** 本机存消息（桌面端）：对账后把落下的会话都在后台拉齐，离线也能看、能搜；没有的只在打开会话时拉。 */
  prefetch?: boolean
  /** 测试注入。 */
  random?: () => number
  now?: () => number
  /** 发送响应超时（ws.md：5 秒无响应同 id 重发）。 */
  sendTimeoutMs?: number
  /** 发送失败判定时长（ws.md：2 分钟仍没成功标失败）。 */
  sendGiveUpMs?: number
}

export type MessageSendStatus = 'sending' | 'sent' | 'failed'

export interface SendStateChange {
  convId: number
  msgId: string
  status: MessageSendStatus
  errorMsg?: string
}

export interface RemindEvent {
  convId: number
  msgId: string
  seq: number
  sender: { id: number; display_name: string }
  summary: string
}

/** 发送队列里的一条消息。 */
export interface OutgoingMessage {
  msgId: string
  convId: number
  kind: string
  content: unknown
  hlc: string
  /** AI 对话里的提问。没被接受就马上标失败，不占着队列等：等的时候别的会话也发不出去。 */
  ask?: AskOptions
}

/** 降级时接手发送（p2p/direct.ts）：返回 true 表示已经改走直连，false 留在发送队列里等服务端恢复。 */
/** 换过编号的消息在本地库里的键，最多记多少条。 */
const RENUMBERED_KEY = 'p2p.renumbered'
/** 收到的、编号被占用的那些的编号，也最多记这么多条。 */
const TAKEN_KEY = 'p2p.taken'
const MAX_RENUMBERED = 1000

export interface DirectSender {
  active(): boolean
  send(msg: OutgoingMessage): Promise<boolean>
  /** 收了一半文件的直连消息已经存档；msg 是存档前的。 */
  archived?(msg: StoredMessage): void
  /** 直连消息的编号从 from 换成了 msg.id。 */
  moved?(from: string, msg: StoredMessage): void
  /** 收到过的一条直连消息由发送者换了编号存档：old 已经去掉，以后是 msg。 */
  merged?(old: StoredMessage, msg: StoredMessage): void
  /** 服务端来的一条直连消息，本机第一次有了序号。 */
  stored?(msg: StoredMessage): void
}

/** 本地数据变了以后往外发的两种通知。 */
interface Notify {
  list(): void
  msgs(convId: number): void
}

type Events = {
  conversations: void
  messages: number
  sendState: SendStateChange
  remind: RemindEvent
  retention: { messages_before: string | null; files_before: string | null }
  orgChanged: void
  stickersChanged: void
  direct: StoredMessage
  members: { convId: number; seq: number }
}

function emitter<E extends Record<string, unknown>>() {
  const map = new Map<keyof E, Set<Listener<never>>>()
  return {
    on<K extends keyof E>(key: K, cb: Listener<E[K]>): () => void {
      let set = map.get(key)
      if (!set) {
        set = new Set()
        map.set(key, set)
      }
      set.add(cb as Listener<never>)
      return () => set.delete(cb as Listener<never>)
    },
    emit<K extends keyof E>(key: K, value: E[K]): void {
      for (const cb of map.get(key) ?? []) (cb as Listener<E[K]>)(value)
    },
  }
}

type Listener<T> = (value: T) => void

/** 还缺文件的降级消息隔多久重取一次；都没有就等下次上线或打开会话。 */
const FILE_RETRY_MS = [5_000, 15_000, 60_000, 300_000, 900_000]
const FILES_KEY = 'files.missing'
/** 后台拉齐没成功的会话隔多久再试；都不成就等下次上线或打开会话。 */
const LATE_RETRY_MS = [5_000, 30_000]
/** 服务端没有值就不返回的会话字段：响应里没有就是没有，要写明清掉，不然按字段合并会一直留着旧值（解除了全员禁言仍当成禁言）。 */
const ABSENT: Partial<StoredConversation> = {
  name: undefined, title: undefined, owner_id: undefined, notice: undefined, mute_all: undefined,
  left_seq: undefined, mention_seq: undefined, hidden_seq: undefined, readonly_reason: undefined,
}
/** 清理过期消息以后再对账：最少等多久、再随机加上最多多久。全部在线终端同时收到清理的推送，不能一起来。 */
const PRUNE_RECONCILE_MS = [1_000, 9_000] as const
/** 每次登录成功服务端也推一次清理：刚对过账的，未读数已经是清理以后的，不用再对。 */
const FRESH_RECONCILE_MS = 60_000
/** 对账没成功、连接还在时隔多久再对账，一直试到成功：对账不成，整个客户端都是旧的，排队的消息也不发。 */
const RECONCILE_RETRY_MS = [5_000, 10_000, 20_000, 40_000, 60_000]
/** 未读的消息被撤回、本机没有原消息：在这么久以内随机挑个时间重取会话，大群里不能一起来。 */
const RECOUNT_SPREAD_MS = 3_000
/** 最多记这么多条，多了丢掉最早的。 */
const MAX_MISSING = 200

const REMIND_DEDUP_MS = 30 * 60 * 1000

/** 会话列表的排序：置顶优先，其后按最后一条消息的 (hlc, id) 倒序，新的在前。 */
function compareConversations(a: StoredConversation, b: StoredConversation): number {
  if (!!a.pinned !== !!b.pinned) return a.pinned ? -1 : 1
  const lastA = lastMessageOf(a)
  const lastB = lastMessageOf(b)
  // 还没有消息的会话（刚建的单聊、文件传输助手）排在有消息的后面
  if (!lastA || !lastB) return lastA ? -1 : lastB ? 1 : b.id - a.id
  return compareMessageOrder(lastB, lastA)
}

/**
 * 会话对象上的最后一条消息。seq 是会话内的序号，只在同步里用，不能拿来给会话排序
 * （同步规则 §1：seq 不用于显示排序）——消息多的老会话会一直压住刚来消息的新会话。
 */
function lastMessageOf(conv: StoredConversation): { hlc: string; id: string } | undefined {
  const last = conv.last_msg as Partial<StoredMessage> | undefined
  if (!last || typeof last.hlc !== 'string' || typeof last.id !== 'string') return undefined
  return { hlc: last.hlc, id: last.id }
}

/**
 * 本机有的直连消息已经由自己或别人补传：换成服务端的内容，原文和签名用不着了。
 * 例外：服务端还缺文件（file.id 为 0）而本机有，仍算没补传，由本机带着文件再交一次。
 */
function archivedP2P(p2p: P2PState, msg: StoredMessage): P2PState {
  const file = (msg.content as { file?: { id?: number } } | undefined)?.file
  if (file?.id === 0 && p2p.path && p2p.state === 'pending') return { ...p2p, unread: undefined }
  return { ...p2p, state: 'archived', raw: undefined, sig: undefined, unread: undefined, saving: undefined, stale: undefined }
}

/** 换了编号的那条接过来的：收下的文件、看没看过；原文是按原来的编号签的，用不上了。 */
function twinP2P(old: StoredMessage): P2PState {
  return { ...old.p2p!, state: 'archived', was: old.p2p!.was ?? old.id, reason: undefined, raw: undefined, sig: undefined, unread: undefined, saving: undefined, stale: undefined }
}

/** 降级消息补传时没有带文件：等发送者补上。 */
function lacksFile(msg: StoredMessage): boolean {
  const c = msg.content as { file?: { id?: number } } | undefined
  return msg.origin === 'p2p' && msg.seq !== undefined && !msg.recalled && c?.file?.id === 0
}

interface ReceivedKey {
  sender?: number
  /** 签名原文里的。 */
  hlc: string
  /** 服务端说过编号被占用。 */
  taken: boolean
  /** 签名原文里的内容，见 wordsOf。 */
  words: string
}
/** 用来认是不是同一条的内容：种类、正文、文件的名称和大小。 */
function wordsOf(kind: string, content: unknown): string {
  const c = (content ?? {}) as { text?: string; file?: { name: string; size: number } }
  return JSON.stringify([kind, c.text, c.file?.name, c.file?.size])
}
/** 直连收到的 msg 和本机同一个编号的是不是同一条：发送者、内容都一样。撤回了的没有内容可比，只看发送者。 */
export function sameDirect(known: StoredMessage, msg: Pick<StoredMessage, 'sender_id' | 'kind' | 'content'>): boolean {
  if ((known.sender_kind ?? 'user') !== 'user' || known.sender_id !== msg.sender_id) return false
  return (!!known.recalled && !known.p2p?.raw) || receivedKey(known).words === wordsOf(msg.kind, msg.content)
}
/** 发送者签的时间：收到时晚于本机时钟的，本机存的 hlc 改早过（displayHlc），服务端存的是原来的。 */
const sentHlc = (m: StoredMessage): string => decodeRaw(m.p2p?.raw)?.hlc ?? m.hlc
function receivedKey(m: StoredMessage): ReceivedKey {
  const signed = decodeRaw(m.p2p?.raw)
  return { sender: m.sender_id, hlc: signed?.hlc ?? m.hlc, taken: m.p2p?.reason === OfflineRejectIDConflict, words: wordsOf(m.kind, signed ? signed.content : m.content) }
}

/** 晚于服务端时钟的，入库时改成服务端当时的。改过的正好是入库的时间；比入库早的是原来的时间，那是说过同样的话的另一条。 */
const clamped = (sent: string, stored: StoredMessage): boolean =>
  BigInt(stored.hlc) < BigInt(sent) && Number(BigInt(stored.hlc) >> 16n) >= Date.parse(stored.created_at ?? '')
const sameTime = (sent: string, stored: StoredMessage, loose: boolean): boolean => stored.hlc === sent || (loose && clamped(sent, stored))

/** 编号不同的是不是同一条：发送者、内容、发出时间（sent 是 direct 的 sentHlc）都一样。loose 时入库时改早了的也算。 */
function sameMessage(direct: StoredMessage, sent: string, stored: StoredMessage, loose: boolean): boolean {
  if (stored.origin !== 'p2p' || stored.seq === undefined || stored.sender_kind !== 'user' || stored.sender_id !== direct.sender_id || stored.kind !== direct.kind) return false
  return sameTime(sent, stored, loose) && (!!stored.recalled || wordsOf(direct.kind, direct.content) === wordsOf(stored.kind, stored.content))
}

function quoteOf(msg: StoredMessage): MsgQuote | undefined {
  return (msg.content as { quote?: MsgQuote } | undefined)?.quote
}

/** 引用的那条撤回了：摘要是它的原文，去掉；序号和发送者留着。没引用它的原样返回。 */
function withoutSummary(msg: StoredMessage, msgId: string): StoredMessage {
  const quote = quoteOf(msg)
  if (quote?.msg_id !== msgId || !quote.summary) return msg
  return { ...msg, content: { ...(msg.content as object), quote: { ...quote, summary: '' } } }
}

/** 引用的那条从 from 换成了 to；没引用它的原样返回。 */
function requote<T>(content: T, from: string, to: string): T {
  const quote = (content as { quote?: MsgQuote } | undefined)?.quote
  return quote?.msg_id === from ? { ...content, quote: { ...quote, msg_id: to } } : content
}

/** 直连未读少了 n 条以后会话上要改的；减到 0 时 @ 标记一起清掉。 */
function lessLocalUnread(conv: StoredConversation, n: number): Pick<StoredConversation, 'unread_local' | 'mention_local'> {
  const left = Math.max(0, (conv.unread_local ?? 0) - n)
  return left ? { unread_local: left } : { unread_local: 0, mention_local: undefined }
}

function mentionsMe(msg: StoredMessage, me: number): boolean {
  const c = msg.content as { mentions?: number[]; mention_all?: boolean } | undefined
  return !!(c?.mentions?.includes(me) || c?.mention_all)
}

export class SyncEngine {
  private readonly client: ImClient
  readonly store: SyncStore
  readonly hlc: HlcClock
  private readonly options: SyncEngineOptions
  private readonly events = emitter<Events>()

  /** 当前登录用户。 */
  myId = 0
  private openedConvId = 0
  private started = false
  /** 登录的代数：应用层发请求前记下，响应回来时变了就是换过登录（同一个人退出再登录也算），那份数据不能再写进来。 */
  get epoch(): number {
    return this.gen
  }

  /** start/stop 的代数：登出后仍在飞行中的对账、补拉、发送结果一律丢弃。 */
  private gen = 0
  private offs: Array<() => void> = []
  private reconciling: Promise<boolean> | undefined
  /** 对账的轮次：断线时上一次可能还在写库，重连后新的一次开始，旧的就停下。 */
  private reconcileRound = 0
  private reconcileTries = 0
  private reconcileTimer?: ReturnType<typeof setTimeout>
  /** 最近一次对账是什么时候开始的（本机时间）。 */
  private reconciledAt = 0
  /** 本次登录期间撤回的（消息 ID → 撤回标记）：撤回之前取、之后才到的那份，或引用它的，可能还带着原文。 */
  private readonly recalledAhead = new Map<string, StoredMessage['recalled']>()
  /** 收到过的个人设置（会话 → 内容和第几次）：请求发出之后又改过的，晚到的会话对象不能改回去。 */
  private readonly settingsHere = new Map<number, { tick: number; pinned: boolean; muted: boolean; hidden_seq?: number }>()
  /** 收到过的 AI 对话标题，做法同上。 */
  private readonly titledHere = new Map<number, { tick: number; title: string }>()
  private settingsTick = 0
  /**
   * 各会话的资料已经算到的序号（最近一份会话对象的 max_seq、用过的系统消息，取较大的）：比它旧的会话对象、系统消息都不能再改资料。
   * 不能用会话的 max_seq 代替：自己发的消息先得到序号时会推高它，排在前面的系统消息还没用上。
   */
  private readonly profiledTo = new Map<number, number>()
  /** 拉取中的会话（防止重复补拉）：后来的等同一次的结果，那次失败它也失败。断线后不再算数。 */
  private readonly filling = new Map<number, Promise<void>>()
  /** 清理过几次聊天记录缓存：清理之前就在取的那一页不能再写进来，它和清理后重新拉的中间会缺一段。 */
  private clears = 0
  /** 缺口期间提前到达的消息。 */
  private readonly early = new Map<number, StoredMessage[]>()
  /** 收到过 card_updated 的卡片（消息 ID → 第几次推送）：晚到的查询结果不能盖掉它。 */
  private readonly cardPushes = new Map<string, number>()
  private cardTick = 0
  /** 未读数已由服务端算到的序号（会话对象、read.push、read.mark 响应里的 max_seq）：只有更新的消息才在本地加未读。 */
  private readonly countedTo = new Map<number, number>()
  /** 在 countedTo 之后由本地加进未读的序号：晚到的会话对象不含它们时要补回去。 */
  private readonly countedHere = new Map<number, number[]>()
  /** 等着重取未读数的会话。 */
  private readonly recounting = new Set<number>()
  /** 从列表移除过的空会话：没有消息时服务端记的 hidden_seq 是 0，和没移除分不开。有了消息就重新出现。 */
  private readonly hiddenEmpty = new Set<number>()
  /** 排队执行：未读数、最后一条等是先读后写，推送、响应、对账同时到时不能交错。里面不放网络请求。 */
  private applying: Promise<void> = Promise.resolve()
  /** firstAt：第一次真正发出的时间，断线时排着队的不算。 */
  private readonly outbox: Array<OutgoingMessage & { firstAt: number; nextAt: number; attempts: number; retryTimer?: ReturnType<typeof setTimeout> }> = []
  private direct: DirectSender | undefined
  private flushing = false
  /** 发送队列的重试计时用墙钟（与 HLC 的注入时间源无关；测试的 fake timers 会推进它）。 */
  private readonly wallNow = (): number => Date.now()
  private readonly pendingMarks = new Map<number, number>()
  private readonly markTimers = new Map<number, ReturnType<typeof setTimeout>>()
  private readonly remindedWall = new Map<string, number>()
  /** 还缺文件的降级消息：消息 ID → 会话和序号。服务端补上文件后不再推送，隔一会按序号重取。 */
  private missing = new Map<string, { convId: number; seq: number }>()
  private fileTries = 0
  private fileTimer?: ReturnType<typeof setTimeout>
  /** 后台拉齐的轮次：重新对账或退出登录后，上一轮不再继续。 */
  private lateRound = 0
  private lateTimer?: ReturnType<typeof setTimeout>
  /** 平常的通知：变了就发。 */
  private readonly notify: Notify = {
    list: () => this.events.emit('conversations', undefined),
    msgs: (convId) => this.events.emit('messages', convId),
  }

  constructor(options: SyncEngineOptions) {
    this.options = options
    this.client = options.client
    this.store = options.store ?? createMemorySyncStore(compareMessageOrder)
    this.hlc = options.hlc ?? new HlcClock({ now: options.now })
  }

  // ---- 事件订阅 ----

  onConversations(cb: Listener<void>): () => void {
    return this.events.on('conversations', cb)
  }
  onMessages(cb: Listener<number>): () => void {
    return this.events.on('messages', cb)
  }
  onSendState(cb: Listener<SendStateChange>): () => void {
    return this.events.on('sendState', cb)
  }
  onRemind(cb: Listener<RemindEvent>): () => void {
    return this.events.on('remind', cb)
  }
  onRetention(cb: Listener<Events['retention']>): () => void {
    return this.events.on('retention', cb)
  }
  onOrgChanged(cb: Listener<void>): () => void {
    return this.events.on('orgChanged', cb)
  }
  /** 本人的收藏表情有变化（stickers.md，含本终端发起的修改）：重新取列表。 */
  onStickersChanged(cb: Listener<void>): () => void {
    return this.events.on('stickersChanged', cb)
  }

  /**
   * 群成员变了，会话资料已经写好：成员变化的系统消息第一次写进本机（推送、补拉都算）、本机新有了一个会话、又回到了群里。
   * seq 是知道这件事时的序号：发请求时 max_seq 不小于它，取到的名单就已经包含了。
   */
  onMembers(cb: Listener<{ convId: number; seq: number }>): () => void {
    return this.events.on('members', cb)
  }

  /** 收到一条直连消息（已入库）：界面据此提醒。 */
  onDirect(cb: Listener<StoredMessage>): () => void {
    return this.events.on('direct', cb)
  }

  // ---- 生命周期 ----

  start(): void {
    if (this.started) return
    this.started = true
    this.myId = this.client.user?.id ?? 0
    // 退出时没做完的可能在关了的库上又读过一遍，读到的是空的
    this.received = this.renumbered = undefined
    this.offs.push(this.client.onPush((frame) => this.handlePush(frame)))
    let up = isConnected(this.client.state)
    this.offs.push(
      this.client.onStateChange((state) => {
        // 断线时队列暂停（flush 在 reconcile 后触发）；补传中就已经连上了，补传完转为 online 时不用再对账一遍
        const wasUp = up
        up = isConnected(state)
        if (wasUp && !up) {
          // 响应已经收到、还在写库的对账和拉取不会因断线而失败：重连后不能当成新的一次，断线期间的它们没有
          this.reconciling = undefined
          this.filling.clear()
          this.stopReconcileRetry()
        }
        if (up && !wasUp) void this.reconcile()
      }),
    )
    if (up) void this.reconcile()
    void this.exclusive(() => this.restore())
  }

  /** 读回上次运行留下的：缺文件的消息；时钟不早于本地最新的消息。 */
  private async restore(): Promise<void> {
    const gen = this.gen
    const saved = (await this.store.getMeta(FILES_KEY)) as Array<[string, { convId: number; seq: number }]> | undefined
    const convs = await this.store.listConversations()
    if (gen !== this.gen) return
    this.missing = new Map([...(saved ?? []), ...this.missing])
    this.refetchSoon()
    for (const c of convs) {
      const last = lastMessageOf(c)
      if (last) this.hlc.observe(last.hlc)
    }
  }

  /**
   * 登出或远程擦除：停掉重试计时、退订推送、清空发送队列与本地状态。
   * 存储有 close（桌面端本地库）时只关库，退出登录不删本地库；没有时清空（浏览器端内存）。
   * 换账号重新登录后再 start()，会按新用户重新对账。
   */
  stop(): void {
    this.started = false
    this.gen += 1
    for (const off of this.offs) off()
    this.offs = []
    for (const item of this.outbox) if (item.retryTimer) clearTimeout(item.retryTimer)
    for (const timer of this.markTimers.values()) clearTimeout(timer)
    this.outbox.length = 0
    this.early.clear()
    this.cardPushes.clear()
    this.recalledAhead.clear()
    this.received = undefined
    this.adopted.clear()
    this.replaced.clear()
    this.renumbered = undefined
    this.profiledTo.clear()
    this.settingsHere.clear()
    this.titledHere.clear()
    this.countedTo.clear()
    this.countedHere.clear()
    this.recounting.clear()
    this.hiddenEmpty.clear()
    this.pendingMarks.clear()
    this.markTimers.clear()
    this.remindedWall.clear()
    this.missing.clear()
    if (this.fileTimer) clearTimeout(this.fileTimer)
    this.fileTimer = undefined
    this.stopLate()
    this.stopReconcileRetry()
    this.filling.clear()
    this.openedConvId = 0
    this.reconciling = undefined
    this.reconcileRound += 1
    this.flushing = false
    void (this.store.close ? this.store.close() : this.store.clear())
  }

  // ---- 会话列表 ----

  /** 会话列表（已按置顶 + 最后一条消息倒序；hidden 的会话不出现）。 */
  async listConversations(): Promise<StoredConversation[]> {
    const all = await this.store.listConversations()
    return all
      .filter((c) => !(c.hidden_seq !== undefined && c.max_seq <= c.hidden_seq) && !(c.max_seq === 0 && this.hiddenEmpty.has(c.id)))
      .sort(compareConversations)
  }

  async getConversation(id: number): Promise<StoredConversation | undefined> {
    return this.store.getConversation(id)
  }

  /** 同一会话的本地消息（按 (hlc, id) 排序；含本地发送中的消息）。 */
  async listMessages(convId: number): Promise<StoredMessage[]> {
    return this.store.listMessages(convId)
  }

  async getReadSeq(convId: number): Promise<number | undefined> {
    return this.store.getReadSeq(convId)
  }

  async listMemberReads(convId: number): Promise<MemberRead[]> {
    return this.store.listMemberReads(convId)
  }

  /**
   * 认证成功后对账：sync.convs 替换会话资料 → 冲洗发送队列 → 补齐打开的会话。
   * 返回会话资料有没有取到、全部写进本机；没成时不抛错，连接还在的过一会自己再来。
   */
  async reconcile(): Promise<boolean> {
    if (this.reconciling) return this.reconciling
    if (this.reconcileTimer) clearTimeout(this.reconcileTimer)
    this.reconcileTimer = undefined
    this.reconciledAt = this.wallNow()
    const round = ++this.reconcileRound
    const live = () => round === this.reconcileRound // 退出登录、重连后又开始一次：这一次停下
    this.reconciling = (async () => {
      try {
        const before = await this.store.listConversations() // 发请求之前就有的：响应在路上时新加进来的不在名单里，不能删
        if (!live()) return false
        const since = this.settingsMark
        const res = (await this.client.wsRequest('sync.convs', {})) as { items: StoredConversation[] }
        if (!live()) return false
        const remote = new Set(res.items.map((c) => c.id))
        const late: number[] = []
        await this.batch(async (out) => {
          for (const conv of res.items) {
            if (!live()) return
            if ((conv.last_msg as StoredMessage | undefined)?.origin === 'p2p') late.push(conv.id)
            await this.putSnapshot(conv, since, out)
          }
          // 本地有、响应里没有的会话从列表移除（桌面端本地消息保留）；这期间又来了新消息的不算
          for (const c of before) {
            if (remote.has(c.id)) continue
            await this.exclusive(async () => {
              const now = await this.store.getConversation(c.id)
              if (live() && now && now.max_seq <= c.max_seq) await this.store.removeConversation(c.id)
            })
          }
          out.list()
        })
        if (!live() || !this.outboxOnline()) return false // 写的时候断线了：余下的由重连后那一次做
        this.reconcileTries = 0
        this.flushOutbox()
        this.refetchSoon()
        // 补拉中又断线：重连后再对账、再补
        const opened = this.openedConvId
        if (opened && !late.includes(opened)) this.ensureFilled(opened).catch(() => {})
        if (this.options.prefetch) {
          // 已经拉齐的不会发请求；最近有消息的先拉
          const at = (c: StoredConversation) => lastMessageOf(c)
          const recent = [...res.items].sort((a, b) => (at(a) && at(b) ? compareMessageOrder(at(b)!, at(a)!) : Number(!!at(b)) - Number(!!at(a))))
          for (const c of recent) if (!late.includes(c.id)) late.push(c.id)
        }
        late.sort((a, b) => Number(b === opened) - Number(a === opened)) // 打开着的先拉
        this.stopLate()
        void this.fillLate(late, this.lateRound)
        return true
      } catch {
        // 断线的由重连后那一次做；连接还在的（服务端刚恢复时忙，出错或超时）没有别人会再触发，隔一会自己再来
        if (live() && this.outboxOnline()) this.reconcileLater()
        return false
      } finally {
        if (live()) this.reconciling = undefined
      }
    })()
    return this.reconciling
  }

  /** 从头对一次账：正在进行的那一次可能早就取过会话对象了，等它结束再来。 */
  private async reconcileFresh(): Promise<boolean> {
    const gen = this.gen
    while (this.reconciling) await this.reconciling
    return gen === this.gen && this.reconcile()
  }

  /** 刚收到或发出消息的会话要在列表里：对账可能正好把它移除了（从列表移除过的、新建后还没有消息的），取回来。 */
  private async keepListed(convId: number): Promise<void> {
    const gen = this.gen
    while (this.reconciling) await this.reconciling
    if (gen !== this.gen || (await this.store.getConversation(convId))) return
    const since = this.settingsMark
    const conv = await this.options.fetchConversation?.(convId)
    if (conv && gen === this.gen) await this.putConversation(conv, since)
  }

  /** 间隔逐次加长，再随机加上最多一半：服务端恢复时免得所有终端同时再来。 */
  private reconcileLater(): void {
    const base = RECONCILE_RETRY_MS[Math.min(this.reconcileTries, RECONCILE_RETRY_MS.length - 1)]!
    this.reconcileTries += 1
    this.reconcileTimer = setTimeout(() => void this.reconcile(), base * (1 + (this.options.random ?? Math.random)() / 2))
  }

  private stopReconcileRetry(): void {
    this.reconcileTries = 0
    if (this.reconcileTimer) clearTimeout(this.reconcileTimer)
    this.reconcileTimer = undefined
  }

  /** 逐个拉齐：最后一条是补传的（时间可能比前面的都早，拉齐以后才知道哪条最晚），和桌面端落下的会话。 */
  private async fillLate(convIds: number[], round: number, tries = 0): Promise<void> {
    // 断线了就停：重连后再对账、再补
    const go = () => round === this.lateRound && this.outboxOnline()
    const failed: number[] = []
    for (const id of convIds) {
      if (!go()) return
      try {
        await this.ensureFilled(id)
      } catch {
        failed.push(id) // 只跳过这一个：服务端刚恢复时忙，单个请求会出错或超时
      }
    }
    const delay = LATE_RETRY_MS[tries]
    if (failed.length && delay !== undefined && go()) this.lateTimer = setTimeout(() => void this.fillLate(failed, round, tries + 1), delay)
  }

  private stopLate(): void {
    this.lateRound += 1
    if (this.lateTimer) clearTimeout(this.lateTimer)
    this.lateTimer = undefined
  }

  // ---- 变化通知 ----

  /**
   * 连着写一批本地数据（补拉的一页、对账的全部会话），这一批的变化写完合成一次通知：界面每次都重取整个列表。
   * 只管自己这一批：同时在写的别的批、在线来的新消息照常各自通知。里面不放网络请求。
   */
  private async batch(work: (out: Notify) => Promise<void>): Promise<void> {
    let list = false
    const convs = new Set<number>()
    try {
      await work({ list: () => (list = true), msgs: (convId) => convs.add(convId) })
    } finally {
      if (list) this.notify.list()
      for (const id of convs) this.notify.msgs(id)
    }
  }

  // ---- 打开会话与消息补齐 ----

  /** 打开会话：conv.watch + 从 local_max_seq（或最近一页）补齐。 */
  async openConversation(convId: number): Promise<void> {
    this.openedConvId = convId
    try {
      await this.client.wsRequest('conv.watch', { conv_id: convId })
    } catch {
      /* 接口桩对 watch 返回 {}；失败不阻塞拉消息 */
    }
    await this.ensureFilled(convId)
    if ([...this.missing.values()].some((m) => m.convId === convId)) await this.refetchFiles(convId)
  }

  /**
   * 向上翻历史取回的一页入库：不动会话的未读和最后一条。
   * 从新到旧写：写到一半退出时，写进去的仍和本机原有的相连，下次从最早一条接着往前取，中间不会缺一段。
   * since 是 oldestHere 给的。
   */
  putHistory(items: StoredMessage[], since = this.clears): Promise<void> {
    const gen = this.gen
    return this.exclusive(async () => {
      if (since !== this.clears) return
      for (const msg of [...items].reverse()) {
        const known = await this.knownFor(msg)
        if (gen !== this.gen) return
        await this.store.putMessage(this.merged(known, msg))
        if (known?.id === msg.id && (known.p2p?.saving || known.p2p?.stale)) this.direct?.archived?.(known)
      }
    })
  }

  /**
   * 往前翻历史从哪里接着取：本机最小的序号（没有带序号的消息时是 undefined），和取的时候的 since，取到后传给 putHistory。
   * 两样要一起取，正在清理时等它清完：屏幕上的列表可能是清理以前的，按它取回来的那一页和重新拉的中间会缺一段。
   * 补传的消息序号大、时间早，会显示在最前面，不能用显示在最前的那条。
   */
  async oldestHere(convId: number): Promise<{ seq: number | undefined; since: number }> {
    let seq: number | undefined
    let since = -1
    await this.exclusive(async () => {
      since = this.clears
      for (const m of await this.store.listMessages(convId)) if (m.seq !== undefined && (seq === undefined || m.seq < seq)) seq = m.seq
    })
    return { seq, since }
  }

  /** 从 oldestHere 之后没有清理过。 */
  stillSince(since: number): boolean {
    return since === this.clears
  }

  /**
   * 清理本机的聊天记录缓存（桌面端）：只删服务端还取得回来的，没发出去的、待补传的都留着。
   * 先对一次账，没成就不删：重新进过群的要按最新的 joined_seq 留下以前的消息，旧的会把它们删掉，再也取不回来。
   * 清完重新对账，按平常的规则拉最近一页；正在拉的作废。返回删了几条，本机没有库时是 undefined。
   */
  async clearSynced(): Promise<number | undefined> {
    const gen = this.gen
    const ready = await this.reconcileFresh()
    if (gen !== this.gen) return undefined // 途中退出登录：不能删到下一个账号的
    if (!ready) throw new Error('没有清理，请再试一次')
    let removed: number | undefined
    try {
      await this.exclusive(async () => {
        this.clears += 1
        this.early.clear()
        this.filling.clear()
        this.stopLate()
        removed = await this.store.clearSynced?.()
      })
    } finally {
      if (gen === this.gen && this.outboxOnline()) void this.reconcileFresh() // 没清成也要：正在拉的已经作废了
    }
    return removed
  }

  /** 关闭会话/窗口隐藏：conv.watch 0 + 补报未上报的已读。 */
  async closeConversation(): Promise<void> {
    this.openedConvId = 0
    try {
      await this.client.wsRequest('conv.watch', { conv_id: 0 })
    } catch {
      /* 忽略 */
    }
    await this.flushMarks()
  }

  private ensureFilled(convId: number): Promise<void> {
    const running = this.filling.get(convId)
    if (running) return running
    const run = this.fill(convId).finally(() => {
      if (this.filling.get(convId) === run) this.filling.delete(convId) // 重连、退出登录后可能已经是新的一次
    })
    this.filling.set(convId, run)
    return run
  }

  private async fill(convId: number): Promise<void> {
    const clears = this.clears
    const conv = await this.store.getConversation(convId)
    const localMax = await this.store.getLocalMaxSeq(convId)
    // 本地有消息：已是最新就不拉，否则从 local_max 补缺口
    if (conv && localMax !== undefined && localMax >= conv.max_seq) return
    await this.pullMessages(convId, localMax ?? (await this.startSeq(convId, conv)), clears)
  }

  /**
   * 本地还没有消息的会话从最近一页开始拉。推送、打开、后台拉取用同一个起点，并在拉之前就记进 local_max_seq：
   * 各从各的位置开始，或第一页写到一半退出、下次换了起点，中间那段就再也没有人去拉。更早的由上翻历史去取。
   */
  private async startSeq(convId: number, conv: StoredConversation | undefined): Promise<number> {
    let start = this.latestPageStart(conv)
    if (!conv) return start
    await this.exclusive(async () => {
      const known = await this.store.getLocalMaxSeq(convId)
      if (known === undefined) await this.store.setLocalMaxSeq(convId, start)
      else start = known
    })
    return start
  }

  /** 本地没有消息时从哪个序号之后拉：最近一页，不早于加入时的序号。 */
  private latestPageStart(conv: StoredConversation | undefined): number {
    return Math.max((conv?.max_seq ?? 0) - (this.options.pageSize ?? 200), conv?.joined_seq ?? 0)
  }

  /**
   * 自己发的消息得到序号后推进 local_max_seq。中间有还没收到的消息时（断线期间别人发的、
   * 推送比响应晚到的）先补拉：直接跳过去的话，它们再到时会被当成重复推送丢掉。
   */
  private async advanceAfterSend(conv: StoredConversation | undefined, convId: number, seq: number): Promise<void> {
    const clears = this.clears
    const known = await this.store.getLocalMaxSeq(convId)
    const localMax = known ?? (conv ? await this.startSeq(convId, conv) : seq - 1)
    if (seq > localMax + 1) {
      // 补拉失败时 local_max_seq 不动，下一次推送或打开会话再补
      this.pullMessages(convId, localMax, clears).catch(() => {})
      return
    }
    // 读完序号就清理了：这条也删掉了，照原来的序号记下就没有人再去拉，由清理后的对账拉回来
    await this.exclusive(async () => {
      if (clears === this.clears) await this.store.setLocalMaxSeq(convId, seq)
    })
  }

  /** clears：读 afterSeq 之前的 this.clears；之后清理过就不再往里写。 */
  private async pullMessages(convId: number, afterSeq: number, clears: number): Promise<void> {
    const gen = this.gen
    let after = afterSeq
    for (;;) {
      const res = (await this.client.wsRequest('sync.msgs', {
        conv_id: convId,
        after_seq: after,
        limit: 200,
      })) as { items: StoredMessage[]; has_more: boolean }
      await this.batch(async (out) => {
        for (const msg of res.items) {
          if (gen !== this.gen) return
          await this.exclusive(async () => {
            if (clears === this.clears) await this.storeMessage(msg, out)
          })
        }
        const last = res.items.at(-1)
        // 写到一半退出登录、清理了缓存：没写进去的不能算收到
        await this.exclusive(async () => {
          if (clears !== this.clears || last?.seq === undefined) return
          after = last.seq
          await this.store.setLocalMaxSeq(convId, after)
        })
        if (gen !== this.gen || clears !== this.clears) return
        if (res.has_more) return
        await this.settleLast(convId, out)
        out.msgs(convId)
      })
      if (!res.has_more || gen !== this.gen || clears !== this.clears) return
    }
  }

  /**
   * 会话上现在是补传的：它可能比前面的都早，按本机消息重取。本机还没拉齐时不取：选出来的不一定最晚，
   * 之后更晚的入库时序号又小于 max_seq，换不上；由拉齐的那次来取。
   */
  private settleLast(convId: number, out = this.notify): Promise<void> {
    return this.exclusive(async () => {
      const conv = await this.store.getConversation(convId)
      if ((conv?.last_msg as StoredMessage | undefined)?.origin !== 'p2p') return
      if (((await this.store.getLocalMaxSeq(convId)) ?? -1) >= conv!.max_seq) await this.pickLast(convId, out)
    })
  }

  /** 会话的最后一条按本机消息的 (hlc, id) 重取；在 exclusive 里调用。要读整个会话，只在最后一条是补传的时候用。 */
  private async pickLast(convId: number, out = this.notify): Promise<void> {
    const last = (await this.store.listMessages(convId)).at(-1)
    if (!last) return // 本机的已经按保留期清掉：用服务端给的
    // 会话上不重复存原文
    await this.store.putConversation({ id: convId, last_msg: last.p2p ? { ...last, p2p: { state: last.p2p.state } } : last })
    out.list()
  }

  /** 要入库的这份是撤回之前取的：去掉原文，标上撤回。 */
  private withoutRecalled(known: StoredMessage | undefined, msg: StoredMessage): StoredMessage {
    const recalled = known?.recalled ?? this.recalledAhead.get(msg.id)
    if (recalled && !msg.recalled) return { ...msg, content: undefined, ai: undefined, recalled }
    const quoted = quoteOf(msg)?.msg_id
    return quoted && this.recalledAhead.has(quoted) ? withoutSummary(msg, quoted) : msg
  }

  /**
   * 服务端给的一条，本机原有的是哪条。编号相同、发送者却不同的不是同一条：本机那条是还没存档的直连消息，不能盖掉，
   * 先挪到新的编号上。在 exclusive 里调用。
   */
  private async knownFor(msg: StoredMessage, out = this.notify): Promise<StoredMessage | undefined> {
    const gen = this.gen
    const known = await this.store.getMessage(msg.conv_id, msg.id)
    if (!known && msg.origin === 'p2p' && gen === this.gen) return this.adoptTwin(msg, out)
    if (!known?.p2p || known.p2p.state === 'archived' || known.seq !== undefined || msg.seq === undefined) return known
    if (gen !== this.gen || (msg.sender_kind === known.sender_kind && msg.sender_id === known.sender_id)) return known
    await this.moveDirect(known, out)
    return undefined
  }

  /** 收到过的、还没有序号的直连消息，会话 → 编号 → 用来认的几项：待补传的，和编号被占用的（在本地库里另记一份编号）。不去读整个会话。 */
  private received?: Promise<Map<number, Map<string, ReceivedKey>>>
  /** 并过去了的，“会话:新的编号”：并的途中两条都查不到。 */
  private readonly adopted = new Set<string>()
  /** 别人发来的、编号被占用的，发送者换成了哪一个：“会话:原来的编号” → 新的编号。 */
  private readonly replaced = new Map<string, string>()

  /** 别人发来的一条编号被占用，发送者换了编号、已经存档的话，现在的编号。 */
  replacedBy(convId: number, msgId: string): string | undefined {
    return this.replaced.get(`${convId}:${msgId}`)
  }

  private receivedAll(): Promise<Map<number, Map<string, ReceivedKey>>> {
    if (this.received) return this.received
    const load = async () => {
      const all = new Map<number, Map<string, ReceivedKey>>()
      const taken = ((await this.store.getMeta(TAKEN_KEY)) ?? []) as Array<[number, string]>
      const list = [...(await this.store.listPending()), ...(await Promise.all(taken.map(([convId, id]) => this.store.getMessage(convId, id))))]
      for (const m of list) {
        if (!m?.p2p?.received_at || m.seq !== undefined || m.p2p.state === 'archived') continue
        all.set(m.conv_id, (all.get(m.conv_id) ?? new Map<string, ReceivedKey>()).set(m.id, receivedKey(m)))
      }
      return all
    }
    const loading = load()
    this.received = loading
    loading.catch(() => this.received === loading && (this.received = undefined))
    return loading
  }

  /** 收到过的有变动：换成 msg，或去掉 id。save 为 false 时调用的人已经 saveTaken 过。 */
  private async noteReceived(convId: number, id: string, msg?: StoredMessage, save = true): Promise<void> {
    const gen = this.gen
    const all = await this.receivedAll()
    if (gen !== this.gen) return
    const known = all.get(convId) ?? new Map<string, ReceivedKey>()
    const before = known.get(id)
    known.delete(id)
    if (msg) known.set(msg.id, receivedKey(msg))
    all.set(convId, known)
    if (save && (before?.taken || known.get(msg?.id ?? '')?.taken)) await this.saveTaken()
  }

  /** 存下被占用的编号。ids 是 convId 里马上要标成被占用的，一起存。 */
  private async saveTaken(convId?: number, ids: string[] = []): Promise<void> {
    const gen = this.gen
    const all = await this.receivedAll()
    if (gen !== this.gen) return
    const soon = new Set(ids)
    const taken = [...all].flatMap(([conv, keys]) => [...keys].filter(([key, k]) => k.taken || (conv === convId && soon.has(key))).map(([key]) => [conv, key]))
    await this.store.putMeta(TAKEN_KEY, taken.slice(-MAX_RENUMBERED))
  }

  /** 服务端新给的一条是不是本机直连收到过的（编号被别人占用，发送者换了一个再补传）。返回本机那条。 */
  private async twinOf(msg: StoredMessage): Promise<StoredMessage | undefined> {
    if (msg.origin !== 'p2p' || msg.seq === undefined) return undefined
    const received = (await this.receivedAll()).get(msg.conv_id) ?? new Map<string, ReceivedKey>()
    const words = wordsOf(msg.kind, msg.content)
    for (const [id, m] of received) {
      // 先比时间和内容再查库：被占用的可能留着很多条。撤回了的没有内容可比
      if (m.sender !== msg.sender_id || !sameTime(m.hlc, msg, m.taken) || (!msg.recalled && m.words !== words)) continue
      const known = await this.store.getMessage(msg.conv_id, id)
      if (!known?.p2p || known.seq !== undefined || known.p2p.state === 'archived') {
        received.delete(id)
        continue
      }
      const direct = await this.unrecalled(known)
      if (sameMessage(direct, m.hlc, msg, m.taken)) return direct
    }
    return undefined
  }

  /** 服务端给的这条直连时已经收到过：不管编号变没变。那时提醒过了。 */
  async hadDirect(msg: StoredMessage): Promise<boolean> {
    // 不排队：补拉可能要等很久，提醒不能跟着等
    return !!((await this.twinOf(msg)) ?? (await this.store.getMessage(msg.conv_id, msg.id))?.p2p) || this.adopted.has(`${msg.conv_id}:${msg.id}`)
  }

  /** 服务端给的这条直连时收到过：去掉本机原来那条，由调用的人接着把 msg 写进来。返回原来那条。 */
  private async adoptTwin(msg: StoredMessage, out: Notify): Promise<StoredMessage | undefined> {
    const gen = this.gen
    const old = await this.twinOf(msg)
    if (!old || gen !== this.gen) return undefined
    await this.dropTwin(old, msg, out)
    return old
  }

  private async dropTwin(old: StoredMessage, msg: StoredMessage, out: Notify): Promise<void> {
    const gen = this.gen
    this.adopted.add(`${msg.conv_id}:${msg.id}`)
    // 撤回了的没有内容可比：时间也不完全一样的可能是另一条，引用不能跟过去
    if (!msg.recalled || sentHlc(old) === msg.hlc) for (const id of [old.id, old.p2p?.was]) if (id) this.replaced.set(`${old.conv_id}:${id}`, msg.id)
    await this.store.removeMessage(old.conv_id, old.id)
    await this.noteReceived(old.conv_id, old.id)
    if (gen !== this.gen) return
    this.direct?.merged?.(old, msg)
    const last = (await this.store.getConversation(old.conv_id))?.last_msg as StoredMessage | undefined
    if (last?.id === old.id && gen === this.gen) await this.store.putConversation({ id: old.conv_id, last_msg: this.withoutRecalled(undefined, msg) })
    out.list()
    out.msgs(old.conv_id)
  }

  /** 编号被占用的直连消息，发送者换了编号的那条已经在本机：并过去，返回 true。list 是这个会话的全部消息，并过去的在里面标上，不会再并一条。 */
  private async joinTwin(old: StoredMessage, list: StoredMessage[], out: Notify): Promise<boolean> {
    if (!old.p2p?.received_at) return false
    const gen = this.gen
    const direct = await this.unrecalled(old)
    const sent = sentHlc(old)
    const find = (loose: boolean) => list.findIndex((m) => m.id !== old.id && (!m.p2p || m.p2p.was === old.id) && sameMessage(direct, sent, m, loose))
    const exact = find(false)
    const at = exact < 0 ? find(true) : exact
    const twin = list[at]
    if (!twin || gen !== this.gen) return false
    list[at] = { ...twin, p2p: twinP2P(old) }
    await this.store.putMessage(list[at])
    if (gen !== this.gen) return true
    if (old.p2p.unread) {
      const conv = await this.store.getConversation(old.conv_id)
      if (conv) await this.store.putConversation({ id: conv.id, ...lessLocalUnread(conv, 1) })
    }
    await this.dropTwin(old, twin, out)
    return true
  }

  /** 自己发的换过编号的消息：“会话:原来的编号” → 新的编号。别人手里还是原来的，来取文件时要认得；存在本地库里。 */
  private renumbered?: Promise<Map<string, string>>

  private renumberedTable(): Promise<Map<string, string>> {
    return (this.renumbered ??= this.store.getMeta(RENUMBERED_KEY).then(
      (v) => new Map(v as Array<[string, string]> | undefined),
      (e) => ((this.renumbered = undefined), Promise.reject(e)),
    ))
  }

  /** 自己发的一条换过编号的话，现在的编号。 */
  async renumberedTo(convId: number, msgId: string): Promise<string | undefined> {
    return (await this.renumberedTable()).get(`${convId}:${msgId}`)
  }

  /** 本机发出的、还没换过编号：可以换一个编号再补传一次。本人在别的终端发的，由那台终端换。 */
  private canRenumber(msg: StoredMessage): boolean {
    return msg.sender_id === this.myId && !!msg.p2p && !msg.p2p.received_at && !msg.p2p.was && msg.p2p.state === 'pending'
  }

  /** 撤回的是占了编号的那条，不是这一条：按签名的原文还原。 */
  private async unrecalled(msg: StoredMessage): Promise<StoredMessage> {
    const signed = msg.recalled && decodeRaw(msg.p2p?.raw)
    if (!signed) return msg
    const quoteId = (signed.content as { quote?: { msg_id: string } }).quote?.msg_id
    const quoted = quoteId ? await this.store.getMessage(msg.conv_id, quoteId) : undefined
    return { ...msg, recalled: undefined, content: localContent(signed, quoted) }
  }

  /**
   * 没存档的直连消息换到新的编号上：自己发的等着重新签名再补传，引用它的一起换；别人发来的留着原文，标成未能存档。
   * 先写新的再删旧的，中间退出了下次接着换，不会多出一条。在 exclusive 里调用。
   */
  private async moveDirect(msg: StoredMessage, out: Notify): Promise<void> {
    const gen = this.gen
    const { conv_id, id } = msg
    const mine = this.canRenumber(msg)
    const list = await this.store.listMessages(conv_id)
    if (gen !== this.gen || (await this.joinTwin(msg, list, out))) return
    const revived = await this.unrecalled(msg)
    if (gen !== this.gen) return
    let next = list.find((m) => m.p2p?.was === id)
    if (!next) {
      next = { ...revived, id: uuid7(), p2p: { ...msg.p2p!, was: id, ...(mine ? { resign: true } : { state: 'rejected', reason: OfflineRejectIDConflict }) } }
      await this.store.putMessage(next)
    }
    const to = next.id
    if (mine) {
      for (const m of list) {
        if (gen !== this.gen) return
        const content = m.seq === undefined && m.id !== id ? requote(m.content, id, to) : m.content
        if (content === m.content) continue
        const own = m.p2p?.state === 'pending' && m.sender_id === this.myId && !m.p2p.received_at
        await this.store.putMessage({ ...m, content, ...(own ? { p2p: { ...m.p2p!, resign: true } } : {}) })
      }
      for (const o of this.outbox) if (o.convId === conv_id) o.content = requote(o.content, id, to)
      const table = await this.renumberedTable()
      if (gen !== this.gen) return
      table.set(`${conv_id}:${id}`, to)
      for (const key of table.keys()) if (table.size > MAX_RENUMBERED) table.delete(key)
      await this.store.putMeta(RENUMBERED_KEY, [...table])
    }
    if (gen !== this.gen) return
    await this.store.removeMessage(conv_id, id)
    if (msg.p2p?.received_at) await this.noteReceived(conv_id, id, next)
    if (gen !== this.gen) return
    this.direct?.moved?.(id, next)
    const last = (await this.store.getConversation(conv_id))?.last_msg as StoredMessage | undefined
    if (gen !== this.gen) return
    if (last?.id === id && last.seq === undefined) {
      await this.store.putConversation({ id: conv_id, last_msg: { ...next, p2p: { state: next.p2p!.state } } })
      out.list()
    }
    out.msgs(conv_id)
  }

  /** 补传时服务端说这几条的编号被占用：自己发的换一个编号，等着再补传一次；别人发来的、换过一次的留着原文和签名，标成未能存档。 */
  idTaken(convId: number, msgIds: string[]): Promise<void> {
    return this.exclusive(async () => {
      const gen = this.gen
      let list: StoredMessage[] | undefined // 整个会话只读一遍
      let noted = false
      // 先记下编号再逐条标：中途退出了，下次启动还认得已经标上的那些；多记的没有影响
      await this.saveTaken(convId, msgIds)
      if (gen !== this.gen) return
      try {
        for (const id of msgIds) {
          const msg = await this.store.getMessage(convId, id)
          if (gen !== this.gen) return
          if (msg?.p2p?.state !== 'pending') continue
          if (this.canRenumber(msg)) {
            await this.moveDirect(msg, this.notify)
            if (gen !== this.gen) return
            continue
          }
          list ??= await this.store.listMessages(convId)
          const joined = gen === this.gen && (await this.joinTwin(msg, list, this.notify))
          if (gen !== this.gen) return
          if (joined) continue
          const kept = await this.unrecalled(msg)
          if (gen !== this.gen) return
          const left: StoredMessage = { ...kept, p2p: { ...msg.p2p, state: 'rejected', reason: OfflineRejectIDConflict } }
          await this.store.putMessage(left)
          noted = true
          if (left.p2p!.received_at) await this.noteReceived(convId, id, left, false)
        }
      } finally {
        if (noted && gen === this.gen) this.notify.msgs(convId)
      }
    })
  }

  /** 这几条里本机已经没有的。排在正在写的后面，还没写完的不会算成没有。 */
  async gone(convId: number, msgIds: string[]): Promise<string[]> {
    const out: string[] = []
    await this.exclusive(async () => {
      for (const id of msgIds) if (!(await this.store.getMessage(convId, id))) out.push(id)
    })
    return out
  }

  /**
   * 服务端给的一条写进本机时要带的改动。有了序号说明服务端已经存下：本机标着发送中、发送失败的去掉
   * （响应没收到，或重启时按失败标的），不然一直显示失败，用户会再发一遍；直连收到的标已存档。
   */
  private merged(known: StoredMessage | undefined, msg: StoredMessage): StoredMessage {
    const next = this.withoutRecalled(known, msg)
    if (!known || msg.seq === undefined) return next
    return { ...next, ...(known.local ? { local: undefined } : {}), ...(known.p2p ? { p2p: known.id === next.id ? archivedP2P(known.p2p, next) : twinP2P(known) } : {}) }
  }

  /**
   * 原消息换成撤回提示，引用它的回复去掉摘要（不管原消息在不在本机）；会话的最后一条一起换，列表和本地库里
   * 都不留原文。在 exclusive 里调用。
   */
  private async markRecalled(convId: number, msgId: string, recalled: StoredMessage['recalled'], out = this.notify): Promise<StoredMessage | undefined> {
    const gen = this.gen
    this.recalledAhead.set(msgId, recalled)
    const orig = await this.store.getMessage(convId, msgId)
    if (gen !== this.gen) return undefined
    if (orig) await this.store.putMessage({ ...orig, content: undefined, ai: undefined, recalled })
    let changed = !!orig
    for (const m of await this.store.listMessages(convId)) {
      if (gen !== this.gen) return undefined
      const next = withoutSummary(m, msgId)
      if (next === m) continue
      await this.store.putMessage(next)
      changed = true
    }
    const last = (await this.store.getConversation(convId))?.last_msg as StoredMessage | undefined
    if (gen !== this.gen) return undefined
    const lastNow = last?.id === msgId ? { ...last, content: undefined, ai: undefined, recalled } : last && withoutSummary(last, msgId)
    if (lastNow !== last) {
      await this.store.putConversation({ id: convId, last_msg: lastNow })
      out.list()
    }
    if (changed) out.msgs(convId)
    return orig
  }

  /** 重新开始数：过一小会取一次，还没有就越隔越久。 */
  private refetchSoon(): void {
    this.fileTries = 0
    this.armRefetch()
  }

  private armRefetch(): void {
    if (this.fileTimer) clearTimeout(this.fileTimer)
    this.fileTimer = undefined
    const delay = FILE_RETRY_MS[this.fileTries]
    if (!this.missing.size || delay === undefined || !this.outboxOnline()) return
    this.fileTimer = setTimeout(() => {
      this.fileTries += 1
      void this.refetchFiles().then(() => this.armRefetch())
    }, delay)
  }

  /**
   * 按序号重取缺文件的消息；补上了的换掉内容，被删掉的不再找。
   * 本机已经没有的（清理掉了）也不再找：单独写回来的话，它和重新拉的最近一页中间会缺一段。
   */
  private async refetchFiles(convId?: number): Promise<void> {
    const gen = this.gen
    const since = this.clears
    for (const [id, m] of [...this.missing]) {
      if (convId !== undefined && m.convId !== convId) continue
      try {
        const res = (await this.client.wsRequest('sync.msgs', { conv_id: m.convId, after_seq: m.seq - 1, limit: 1 })) as { items: StoredMessage[] }
        const here = await this.store.getMessage(m.convId, id)
        if (gen !== this.gen || !this.stillSince(since)) return
        const msg = here && res.items.find((x) => x.id === id)
        if (!msg) await this.setMissing(id, undefined)
        else if (!lacksFile(msg)) await this.applyMessage(msg)
      } catch {
        return // 断线了：重连对账后再取
      }
    }
  }

  private async setMissing(id: string, at: { convId: number; seq: number } | undefined): Promise<void> {
    if (at ? this.missing.has(id) : !this.missing.delete(id)) return
    if (at) {
      this.missing.set(id, at)
      for (const old of this.missing.keys()) {
        if (this.missing.size <= MAX_MISSING) break
        this.missing.delete(old)
      }
      this.refetchSoon()
    }
    await this.store.putMeta(FILES_KEY, this.missing.size ? [...this.missing] : undefined)
  }

  // ---- 推送处理 ----

  private handlePush(frame: Frame): void {
    if (!this.started) return
    const d = frame.d as Record<string, unknown> | undefined
    if (!d) return
    switch (frame.t) {
      case 'msg.push':
        // 取会话或补拉失败（多半是断线）：local_max_seq 没动，重连对账后再补
        this.handleMsgPush(d as unknown as StoredMessage)
          .catch(() => {})
          .then(() => this.keepListed(d.conv_id as number))
          .catch(() => {})
        return
      case 'read.push':
        void this.handleReadPush(d as unknown as { conv_id: number; self?: ReadSelf; members?: MemberRead[] })
        return
      case 'event.push':
        this.handleEvent(d)
        return
      default:
        return
    }
  }

  private async handleMsgPush(msg: StoredMessage): Promise<void> {
    // 未知会话：先取会话对象加入列表（fetchConversation 由应用层注入）
    let conv = await this.store.getConversation(msg.conv_id)
    if (!conv) {
      if (this.options.fetchConversation) {
        const gen = this.gen
        const since = this.settingsMark
        conv = await this.options.fetchConversation(msg.conv_id)
        if (gen !== this.gen) return // 途中退出登录：不能写进下一个账号的数据里
        if (conv) {
          await this.putConversation(conv, since)
        }
      }
      if (!conv) return
    }

    const clears = this.clears
    const localMax = (await this.store.getLocalMaxSeq(msg.conv_id)) ?? (await this.startSeq(msg.conv_id, conv))
    if (msg.seq !== undefined && msg.seq > localMax + 1) {
      // 缺口：先缓存这条，从 local_max 补拉
      const list = this.early.get(msg.conv_id) ?? []
      list.push(msg)
      this.early.set(msg.conv_id, list)
      await this.pullMessages(msg.conv_id, localMax, clears)
      // 补拉后把提前到达的再入库。这个列表整个会话共用，里面可能有重连后才到、前面还缺着的：
      // 照常入库，但 local_max_seq 只推进到连续收到的位置，缺口留给它自己的补拉或下一次
      let moved = false
      const early = this.early.get(msg.conv_id)
      for (const m of early ?? []) {
        await this.exclusive(async () => {
          const top = (await this.store.getLocalMaxSeq(msg.conv_id)) ?? localMax
          if (clears !== this.clears || m.seq! <= top) return // 清理过，由之后的对账拉；补拉已经带回来了
          await this.storeMessage(m)
          if (m.seq !== top + 1) return
          await this.store.setLocalMaxSeq(msg.conv_id, m.seq)
          moved = true
        })
      }
      if (this.early.get(msg.conv_id) === early) this.early.delete(msg.conv_id) // 别的补拉已经删过、又重新放进来的不动
      if (moved) await this.settleLast(msg.conv_id)
      this.events.emit('messages', msg.conv_id)
      return
    }
    if (msg.seq !== undefined && msg.seq <= localMax) {
      // 重复推送丢弃
      return
    }
    await this.exclusive(async () => {
      if (clears !== this.clears) return // 读完序号就清理了：只写这一条，前面的就没有人再去拉。由清理后的对账一起拉回来
      // 会话对象可能比这条补传的推送先到，那时本机还没拉齐，最后一条用了服务端给的这一条：入库后按本机消息重取。
      // 入库时才换上的已经比过时间，不用重取：要读整个会话，停机恢复后这样的推送一来就是一批
      const early = msg.origin === 'p2p' && ((await this.store.getConversation(msg.conv_id))?.last_msg as StoredMessage | undefined)?.id === msg.id
      await this.storeMessage(msg)
      if (msg.seq !== undefined) await this.store.setLocalMaxSeq(msg.conv_id, msg.seq)
      if (early) await this.pickLast(msg.conv_id)
    })
    this.events.emit('messages', msg.conv_id)
  }

  /** 消息入库 + 会话状态联动（未读、mention、last_msg、system 联动）。 */
  private applyMessage(msg: StoredMessage, out = this.notify): Promise<void> {
    return this.exclusive(() => this.storeMessage(msg, out))
  }

  private exclusive(work: () => Promise<void>): Promise<void> {
    const gen = this.gen
    const run = this.applying.then(() => (gen === this.gen ? work() : undefined))
    this.applying = run.catch(() => {})
    return run
  }

  /** 取会话对象之前记下，取到后传给 putConversation：这期间改过的置顶、免打扰、从列表移除以改过的为准。 */
  get settingsMark(): number {
    return this.settingsTick
  }

  /** 应用层从服务端取到会话对象（刷新资料、新建单聊和群）后放进列表；不要直接写 store。since 是发请求之前的 settingsMark。 */
  async putConversation(conv: StoredConversation, since = this.settingsMark): Promise<void> {
    await this.putSnapshot(conv, since)
    this.events.emit('conversations', undefined)
  }

  /** 服务端的会话对象可能比本地旧（取的同时又来了消息、又读了几条）：资料照用，未读和最后一条不能退回去。 */
  private putSnapshot(conv: StoredConversation, since: number, out = this.notify): Promise<void> {
    return this.exclusive(async () => {
      const local = await this.store.getConversation(conv.id)
      const set = this.settingsHere.get(conv.id)
      const next: StoredConversation = { ...ABSENT, ...conv, ...(set && set.tick > since ? { pinned: set.pinned, muted: set.muted, hidden_seq: set.hidden_seq } : {}) }
      const titled = this.titledHere.get(conv.id)
      if (titled && titled.tick > since) next.title = titled.title
      const profiled = this.profiledTo.get(conv.id) ?? 0
      this.profiledTo.set(conv.id, Math.max(profiled, conv.max_seq))
      if (local && local.max_seq > conv.max_seq) {
        next.max_seq = local.max_seq
        next.last_msg = local.last_msg
        if ((local.mention_seq ?? 0) > conv.max_seq) next.mention_seq = local.mention_seq
        // 它读出之后又改了群名、开关了禁言：资料也不能退回去
        if (conv.max_seq < profiled) for (const k of PROFILE_FIELDS) Object.assign(next, { [k]: local[k] })
      } else if (!conv.last_msg) {
        // 消息都过了保留期：写明没有，不然按字段合并会留着本机的旧正文。本人正在发、没发出去的（没有序号）仍要显示
        const unsent = local?.last_msg as StoredMessage | undefined
        next.last_msg = unsent && unsent.seq === undefined ? unsent : undefined
      }
      // 最后一条按时间算：没补传的直连消息、正在发和没发出去的服务端不知道，比服务端给的晚就仍用它
      const last = local && lastMessageOf(local)
      const own = local?.last_msg as StoredMessage | undefined
      if (last && (own?.p2p?.state === 'pending' || (own?.local && own.seq === undefined))) {
        const remote = lastMessageOf(next)
        if (!remote || (remote.id !== last.id && compareMessageOrder(remote, last) < 0)) next.last_msg = own
      }
      const readSeq = (await this.store.getReadSeq(conv.id)) ?? 0
      if (local && (readSeq > (conv.read_seq ?? 0) || conv.max_seq < (this.countedTo.get(conv.id) ?? 0))) {
        // 比已经用过的那份还旧：未读数一概不看
        next.read_seq = Math.max(readSeq, conv.read_seq ?? 0)
        next.unread = local.unread
      } else {
        const later = (this.countedHere.get(conv.id) ?? []).filter((seq) => seq > conv.max_seq)
        this.countedTo.set(conv.id, conv.max_seq)
        this.countedHere.set(conv.id, later)
        if (later.length) next.unread = (conv.unread ?? 0) + later.length
      }
      await this.store.putConversation(next)
      const active = (c: StoredConversation) => !c.status || c.status === 'active'
      if (!local || (!active(local) && active(next))) this.events.emit('members', { convId: conv.id, seq: next.max_seq })
      await this.store.setReadSeq(conv.id, next.read_seq ?? 0, next.unread)
      // 晚补传的消息序号最大、时间却早，服务端给的最后一条是它：本机已经拉齐的按本机消息重取。
      // 没拉齐的先用服务端给的，拉齐时再取（fillLate）：中间可能有更晚的，本机原来那条也可能已经被撤回
      if ((next.last_msg as StoredMessage | undefined)?.origin === 'p2p' && ((await this.store.getLocalMaxSeq(conv.id)) ?? -1) >= next.max_seq) {
        await this.pickLast(conv.id, out)
      }
    })
  }

  /**
   * 服务端给的已读位置和未读数（read.push、read.mark 的响应），未读算到 max_seq 为止：不大于它的消息之后入库不再加，
   * 本地已经加过、比它新的留着加在上面。比用过的那份旧的不看。
   */
  private putRead(convId: number, res: ReadMarkResponse): Promise<void> {
    return this.exclusive(async () => {
      const read = (await this.store.getReadSeq(convId)) ?? 0
      if (res.read_seq < read || (res.read_seq === read && res.max_seq < (this.countedTo.get(convId) ?? 0))) return
      const later = (this.countedHere.get(convId) ?? []).filter((n) => n > res.max_seq)
      this.countedTo.set(convId, res.max_seq)
      this.countedHere.set(convId, later)
      const unread = res.unread + later.length
      await this.store.setReadSeq(convId, res.read_seq, unread)
      if (!(await this.store.getConversation(convId))) return
      await this.store.putConversation({ id: convId, read_seq: res.read_seq, unread })
      this.events.emit('conversations', undefined)
    })
  }

  private async storeMessage(msg: StoredMessage, out = this.notify): Promise<void> {
    const gen = this.gen // 读的途中退出登录了：清空以后不能再写进去
    let recalled: { orig: StoredMessage | undefined; here: boolean } | undefined
    // system 的 recall：把原消息替换为撤回提示（撤回人是事件里的 actor，system 消息的 sender_id 恒为 0）
    if (msg.kind === 'system') {
      const content = msg.content as SystemContent | undefined
      if (content?.event === 'recall' && content.msg_id) {
        const orig = await this.markRecalled(msg.conv_id, content.msg_id, { by_kind: content.actor_kind, by: content.actor_id ?? 0, at: msg.created_at ?? '' }, out)
        const here = this.countedHere.get(msg.conv_id) ?? []
        recalled = { orig, here: orig?.seq !== undefined && here.includes(orig.seq) }
        if (orig) this.countedHere.set(msg.conv_id, here.filter((n) => n !== orig.seq))
      }
    }
    const known = await this.knownFor(msg, out)
    if (gen !== this.gen) return
    msg = this.merged(known, msg)
    await this.store.putMessage(msg)
    if (msg.seq !== undefined && known?.id === msg.id && (known.p2p?.saving || known.p2p?.stale)) this.direct?.archived?.(known)
    if (msg.seq !== undefined && msg.origin === 'p2p' && known?.seq === undefined) this.direct?.stored?.(msg)
    this.hlc.observe(msg.hlc)
    await this.setMissing(msg.id, lacksFile(msg) ? { convId: msg.conv_id, seq: msg.seq! } : undefined)
    if (msg.seq !== undefined) {
      const conv = await this.store.getConversation(msg.conv_id)
      if (conv && gen === this.gen) {
        const update: ConversationPatch = { id: msg.conv_id, max_seq: Math.max(conv.max_seq, msg.seq) }
        // 只按时间比，不看序号：补传的序号大、时间早，几次补拉重叠时入库的先后也不按序号
        const last = lastMessageOf(conv)
        if (!last || last.id === msg.id || compareMessageOrder(last, msg) < 0) update.last_msg = msg
        // 会话对象已经算到它的不用：拉到的历史里的事件比现在的资料旧
        const profile = msg.kind === 'system' && msg.seq > this.profiledFrom(conv) ? systemEventPatch(conv, msg, this.myId, this.options.nameOf) : undefined
        if (profile) {
          Object.assign(update, profile)
          this.profiledTo.set(conv.id, msg.seq)
          if (profile.status === 'active') void this.refetchConversation(conv.id)
        }
        const mine = msg.sender_kind === 'user' && msg.sender_id === this.myId
        const isSystem = msg.sender_kind === 'system'
        const hidden = conv.hidden_seq !== undefined && update.max_seq! <= conv.hidden_seq
        const direct = known?.seq === undefined ? known?.p2p : undefined
        if (direct?.unread) Object.assign(update, lessLocalUnread(conv, 1))
        // 拉到的历史、已经入过库的消息都在未读数里了，不再加；直连收到时看过的也不加，由补传后上报已读
        const seen = !!direct?.received_at && !direct.unread
        // 另一端已经读到它后面的，也不再加
        const read = (await this.store.getReadSeq(conv.id)) ?? 0
        const from = this.countedFrom(conv)
        if (msg.seq > read && known?.seq === undefined && !seen && !mine && !isSystem && msg.recalled === undefined && !hidden) {
          if (msg.seq > from) {
            update.unread = (conv.unread ?? 0) + 1
            this.countedHere.set(conv.id, [...(this.countedHere.get(conv.id) ?? []), msg.seq])
          }
          // 已读的结果只给未读数，不说有没有 @：未读已经算过的也要记
          if (msg.seq > (conv.mention_seq ?? 0) && (mentionsMe(msg, this.myId) || answersMe(msg, conv, this.myId))) update.mention_seq = msg.seq
        }
        // 未读的一条被撤回了：未读数里也去掉。这条撤回已经在服务端给的未读数里的，那边扣过了
        if (recalled && conv.unread && msg.seq > from && known?.seq === undefined) {
          const { orig, here } = recalled
          if (!orig) this.recountSoon(conv.id) // 本机没有原消息，不知道读没读过
          // 看它有没有算进未读，不看它有没有撤回标记：补拉带回来的已经标着撤回，断档里来了又撤回的则没有加过
          else if ((here || (orig.seq ?? 0) <= from) && (orig.seq ?? 0) > read && orig.sender_kind !== 'system' && !(orig.sender_kind === 'user' && orig.sender_id === this.myId)) {
            update.unread = conv.unread - 1
          }
        }
        await this.store.putConversation(update)
        if (msg.kind === 'system' && known?.seq === undefined && MEMBER_EVENTS.has((msg.content as SystemContent | undefined)?.event)) {
          this.events.emit('members', { convId: conv.id, seq: msg.seq })
        }
        out.list()
      }
    }
    out.msgs(msg.conv_id)
  }

  /** 过一会重取会话，用服务端算的未读数；已经等着的不再排。 */
  private recountSoon(convId: number): void {
    if (this.recounting.has(convId)) return
    const gen = this.gen
    this.recounting.add(convId)
    setTimeout(() => {
      if (gen !== this.gen) return
      this.recounting.delete(convId)
      void this.refetchConversation(convId)
    }, RECOUNT_SPREAD_MS * (this.options.random ?? Math.random)())
  }

  /** 又被加回群里：能看到的起点变了，重取会话。没取到就等下次对账。 */
  private async refetchConversation(convId: number): Promise<void> {
    const gen = this.gen
    const since = this.settingsMark
    const conv = await this.options.fetchConversation?.(convId).catch(() => undefined)
    if (conv && gen === this.gen) await this.putConversation(conv, since)
  }

  /** 资料已经算到的序号；这次登录还没有取过会话对象的（桌面端从本地库读出来的），从它现在的 max_seq 算起。 */
  private profiledFrom(conv: StoredConversation): number {
    let seq = this.profiledTo.get(conv.id)
    if (seq === undefined) this.profiledTo.set(conv.id, (seq = conv.max_seq))
    return seq
  }

  private countedFrom(conv: StoredConversation): number {
    let seq = this.countedTo.get(conv.id)
    if (seq === undefined) this.countedTo.set(conv.id, (seq = conv.max_seq)) // 应用层放进来的会话（新建的单聊、群）
    return seq
  }

  private async handleReadPush(d: { conv_id: number; self?: ReadSelf; members?: MemberRead[] }): Promise<void> {
    if (d.self) {
      await this.putRead(d.conv_id, d.self) // 多端的未读数因此同步清零
    }
    if (d.members) {
      await this.store.putMemberReads(d.conv_id, d.members)
      this.events.emit('messages', d.conv_id)
    }
  }

  private handleEvent(d: Record<string, unknown>): void {
    switch (d.kind) {
      case 'conv_settings': {
        const id = d.conv_id as number
        const set = { pinned: d.pinned as boolean, muted: d.muted as boolean, hidden_seq: (d.hidden_seq as number) || undefined } // 0 表示没有移除
        this.settingsHere.set(id, { ...set, tick: (this.settingsTick += 1) })
        void this.exclusive(async () => {
          if (!(await this.store.getConversation(id))) return
          await this.store.putConversation({ id, ...set })
          this.events.emit('conversations', undefined)
        })
        return
      }
      case 'msg_remind': {
        const seq = d.seq as number
        const msgId = d.msg_id as string
        // 本人已读则不弹；同一条消息 30 分钟内不重复提醒
        void (async () => {
          const readSeq = (await this.store.getReadSeq(d.conv_id as number)) ?? 0
          if (readSeq >= seq) return
          const last = this.remindedWall.get(msgId)
          if (last !== undefined && this.wallNow() - last < REMIND_DEDUP_MS) return
          this.remindedWall.set(msgId, this.wallNow())
          this.events.emit('remind', {
            convId: d.conv_id as number,
            msgId,
            seq,
            sender: d.sender as { id: number; display_name: string },
            summary: d.summary as string,
          })
        })()
        return
      }
      case 'retention': {
        const messagesBefore = d.messages_before as string | null
        if (messagesBefore) void this.pruneBefore(messagesBefore).catch((e: unknown) => console.error('清理过期消息失败', e))
        this.events.emit('retention', { messages_before: messagesBefore, files_before: d.files_before as string | null })
        return
      }
      case 'card_updated': {
        const [convId, msgId] = [d.conv_id as number, d.msg_id as string]
        this.cardPushes.set(msgId, ++this.cardTick)
        // 还在等补拉的那条也换成新的
        const early = this.early.get(convId)
        early?.forEach((m, i) => m.id === msgId && (early[i] = { ...m, content: d.content }))
        void this.putCard(convId, msgId, d.content)
        return
      }
      case 'ai_chat_updated': {
        const [id, title] = [d.conv_id as number, d.title as string]
        this.titledHere.set(id, { title, tick: (this.settingsTick += 1) })
        void this.exclusive(async () => {
          if (!(await this.store.getConversation(id))) return
          await this.store.putConversation({ id, title })
          this.events.emit('conversations', undefined)
        })
        return
      }
      case 'org_changed':
        this.events.emit('orgChanged', undefined)
        return
      case 'stickers_changed':
        this.events.emit('stickersChanged', undefined)
        return
      default:
        return // 不认识的 kind 忽略
    }
  }

  /** 过了保留期的消息从本机删掉。会话上的最后一条是另存的一份，带着正文，也要清；还没发出去的没有 created_at，不动。 */
  private pruneBefore(cutoff: string): Promise<void> {
    return this.exclusive(async () => {
      const gen = this.gen
      await this.store.pruneMessagesBefore(cutoff)
      const at = Date.parse(cutoff)
      for (const conv of await this.store.listConversations()) {
        const last = conv.last_msg as StoredMessage | undefined
        if (gen !== this.gen) return // 途中退出登录：不能再往清空了的库里写
        if (!last?.created_at || !(Date.parse(last.created_at) < at)) continue
        await this.store.putConversation({ id: conv.id, last_msg: undefined })
        await this.pickLast(conv.id) // 时间早、后来才补传入库的还没过期
      }
      this.events.emit('conversations', undefined)
      if (this.openedConvId) this.events.emit('messages', this.openedConvId)
      // 过期的未读、@本人的有多少本机算不准：隔一会再对一次账。已经排着一次、刚对过的不用
      if (this.reconcileTimer || this.wallNow() - this.reconciledAt < FRESH_RECONCILE_MS) return
      const unsure = (await this.store.listConversations()).some((c) => c.unread || (c.mention_seq ?? 0) > (c.read_seq ?? 0))
      if (gen !== this.gen || !unsure || !this.outboxOnline()) return
      const [least, spread] = PRUNE_RECONCILE_MS
      this.reconcileTimer = setTimeout(() => void this.reconcile(), least + spread * (this.options.random ?? Math.random)())
    })
  }

  // ---- 发送队列 ----

  /** 入队一条待发消息：本地先落库显示“发送中”，队列按序冲洗。 */
  async sendMessage(convId: number, kind: string, content: unknown, ask?: AskOptions): Promise<string> {
    const id = uuid7()
    const hlc = this.hlc.now()
    const msg: StoredMessage = {
      conv_id: convId,
      id,
      sender_kind: 'user',
      sender_id: this.myId,
      kind,
      content,
      hlc,
      origin: 'online',
      local: { status: 'sending', ...(ask && { ask }) },
    }
    await this.store.putMessage(msg)
    // 会话列表立刻显示“我：…”，不等服务端确认
    await this.exclusive(async () => {
      const existing = await this.store.getConversation(convId)
      if (!existing) return
      this.countedFrom(existing)
      this.profiledFrom(existing)
      await this.store.putConversation({ id: convId, last_msg: msg })
      this.events.emit('conversations', undefined)
    })
    this.events.emit('messages', convId)
    const item: OutgoingMessage = { msgId: id, convId, kind, content, hlc, ...(ask && { ask }) }
    if (this.direct?.active() && (await this.direct.send(item))) return id
    this.outbox.push({ ...item, firstAt: 0, nextAt: this.wallNow(), attempts: 0 })
    this.flushOutbox()
    return id
  }

  // ---- 降级直连（docs/design/降级状态机.md）----

  setDirect(direct: DirectSender | undefined): void {
    this.direct = direct
  }

  /** 进入降级：排队的消息逐条改走直连（消息 ID 和 HLC 不变），走不了的留在队列里。 */
  async divertOutbox(): Promise<void> {
    for (const item of [...this.outbox]) {
      if (!this.direct?.active()) return
      if (!(await this.direct.send(item))) continue
      this.dequeue(item)
    }
  }

  /** 改走直连和经服务器发送可能碰到一起，只能按这一条本身删，不能按位置删。 */
  private dequeue(item: OutgoingMessage): void {
    const i = this.outbox.findIndex((o) => o.msgId === item.msgId)
    if (i >= 0) this.outbox.splice(i, 1)
  }

  /** 改一条本地消息：和推送、对账排队执行，不会互相盖掉。fn 返回 undefined 表示不改。 */
  patchMessage(convId: number, msgId: string, fn: (msg: StoredMessage) => StoredMessage | undefined): Promise<void> {
    return this.exclusive(async () => {
      const msg = await this.store.getMessage(convId, msgId)
      const next = msg && fn(msg)
      if (!next) return
      await this.store.putMessage(next)
      if (msg.p2p?.unread && !next.p2p?.unread) await this.takeLocalUnread(convId, 1)
      this.events.emit('messages', convId)
      // 会话的最后一条就是它：发送中、发送失败跟着变，会话列表要显示
      const conv = await this.store.getConversation(convId)
      const last = conv?.last_msg as StoredMessage | undefined
      if (last?.id === msgId) {
        if (last.local?.status === next.local?.status) return
        await this.store.putConversation({ id: convId, last_msg: { ...last, local: next.local } })
      } else if (conv && next.local?.status === 'failed' && next.seq === undefined && (!last || compareMessageOrder(last, next) < 0)) {
        // 等着发的时候最后一条换成了服务端给的：没发出去的比它晚，换回来
        await this.store.putConversation({ id: convId, last_msg: next })
      } else return
      this.events.emit('conversations', undefined)
    })
  }

  /** 从会话的直连未读里减掉几条；在 exclusive 里调用。 */
  private async takeLocalUnread(convId: number, n: number): Promise<void> {
    const conv = await this.store.getConversation(convId)
    if (!conv?.unread_local) return
    await this.store.putConversation({ id: convId, ...lessLocalUnread(conv, n) })
    this.events.emit('conversations', undefined)
  }

  /** 直连消息入库（自己发的和收到的）：更新会话的最后一条，收到的加未读；这个编号已经有的不动，返回 false。 */
  async insertDirect(msg: StoredMessage): Promise<boolean> {
    let added = false
    const mine = msg.sender_id === this.myId
    await this.exclusive(async () => {
      const known = await this.store.getMessage(msg.conv_id, msg.id)
      if (known && (!known.local || known.sender_id !== msg.sender_id)) return
      added = true
      // 原来排在发送队列里的：去掉“发送中”
      if (msg.p2p?.received_at) await this.noteReceived(msg.conv_id, msg.id, msg)
      await this.store.putMessage({ ...msg, local: undefined, ...(mine || !msg.p2p ? {} : { p2p: { ...msg.p2p, unread: true } }) })
      const conv = await this.store.getConversation(msg.conv_id)
      if (conv) {
        const last = lastMessageOf(conv)
        const update: ConversationPatch = { id: conv.id }
        if (!last || last.id === msg.id || compareMessageOrder(last, msg) < 0) update.last_msg = { ...msg, p2p: { state: 'pending' } } // 会话上不重复存原文
        if (!mine) {
          update.unread_local = (conv.unread_local ?? 0) + 1
          if (mentionsMe(msg, this.myId)) update.mention_local = true
        }
        // 从列表移除过的会话来了新消息：重新出现（同服务端的规则）
        this.hiddenEmpty.delete(conv.id)
        if (conv.hidden_seq !== undefined && conv.max_seq <= conv.hidden_seq) update.hidden_seq = undefined
        await this.store.putConversation(update)
        this.events.emit('conversations', undefined)
      }
      this.events.emit('messages', msg.conv_id)
    })
    if (added && !mine) this.events.emit('direct', msg)
    return added
  }

  /** 从本地最大序号补拉一个会话（补传后取回服务端的内容和别人补传的消息）。 */
  async catchUp(convId: number): Promise<void> {
    await this.keepListed(convId) // 只在直连时聊过的单聊，对账时服务端还没有它
    const clears = this.clears
    const after = (await this.store.getLocalMaxSeq(convId)) ?? (await this.startSeq(convId, await this.store.getConversation(convId)))
    await this.pullMessages(convId, after, clears)
  }

  /** 从本地删掉一条消息；正好是会话的最后一条时换成前一条。 */
  dropMessage(convId: number, msgId: string): Promise<void> {
    return this.exclusive(async () => {
      if ((await this.store.getMessage(convId, msgId))?.p2p?.unread) await this.takeLocalUnread(convId, 1)
      await this.store.removeMessage(convId, msgId)
      const conv = await this.store.getConversation(convId)
      if (conv && lastMessageOf(conv)?.id === msgId) {
        // 先清掉：本机没有别的消息时，列表和本地库里也不能留着它的原文
        await this.store.putConversation({ id: convId, last_msg: undefined })
        await this.pickLast(convId)
        this.notify.list()
      }
      this.events.emit('messages', convId)
    })
  }

  /** 看过了几条直连收到的消息；降级时（all）服务端给的未读数也先清零，已读位置等恢复后再上报。 */
  viewDirect(convId: number, ids: string[], all: boolean): Promise<void> {
    return this.exclusive(async () => {
      for (const id of ids) {
        const msg = await this.store.getMessage(convId, id)
        if (!msg?.p2p?.unread) continue
        await this.store.putMessage({ ...msg, p2p: { ...msg.p2p, unread: undefined } })
      }
      const conv = await this.store.getConversation(convId)
      if (!conv || !(conv.unread_local || (all && conv.unread))) return
      await this.store.putConversation({ id: convId, ...(all ? { unread: 0 } : {}), unread_local: 0, mention_local: undefined })
      this.events.emit('conversations', undefined)
    })
  }

  /** 手动重发失败的消息：仍用同一个 id，回到队首保持顺序；降级时先试直连。ask：AI 对话里的提问改用这次的选项。 */
  resend(convId: number, msgId: string, ask?: AskOptions): void {
    const i = this.outbox.findIndex((o) => o.msgId === msgId && o.convId === convId)
    if (i >= 0) return // 已在队列中等待重试
    void (async () => {
      const msg = await this.store.getMessage(convId, msgId)
      if (!msg) return
      const asking = ask ?? msg.local?.ask
      const item: OutgoingMessage = { msgId, convId, kind: msg.kind, content: msg.content, hlc: msg.hlc, ...(asking && { ask: asking }) }
      if (this.direct?.active() && (await this.direct.send(item))) return
      this.outbox.unshift({ ...item, firstAt: 0, nextAt: this.wallNow(), attempts: 0 })
      await this.patchMessage(convId, msgId, (m) => ({ ...m, local: { status: 'sending', ...(item.ask && { ask: item.ask }) } }))
      this.flushOutbox()
    })()
  }

  private outboxOnline(): boolean {
    return isConnected(this.client.state)
  }

  private flushOutbox(): void {
    if (this.flushing || !this.outboxOnline()) return
    const item = this.outbox[0]
    if (!item) return
    this.flushing = true
    const gen = this.gen

    const finish = (status: 'sent' | 'failed', errorMsg?: string) => {
      // 发的时候已经改走直连了：不标失败，由补传交给服务端
      const diverted = !this.outbox.some((o) => o.msgId === item.msgId)
      this.dequeue(item)
      this.flushing = false
      void (async () => {
        if (gen !== this.gen) return
        if (diverted) return this.flushOutbox()
        await this.patchMessage(item.convId, item.msgId, (msg) => {
          if (msg.seq !== undefined) status = 'sent' // 等响应时补拉已经带回来了：服务端存下了，不能标失败
          return { ...msg, local: status === 'sent' ? undefined : { status: 'failed', error: errorMsg, failedAt: this.wallNow(), ...(item.ask && { ask: item.ask }) } }
        })
        if (gen !== this.gen) return
        this.events.emit('sendState', { convId: item.convId, msgId: item.msgId, status, errorMsg: status === 'sent' ? undefined : errorMsg })
        this.flushOutbox() // 下一条
      })()
    }

    const retryLater = (delayMs: number, giveUp: boolean) => {
      this.flushing = false
      item.attempts += 1
      if (giveUp) {
        finish('failed', '发送超时，请手动重发')
        return
      }
      item.nextAt = this.wallNow() + delayMs
      // 等响应时这一条被删掉了：不用等，接着发后面的
      if (!this.outbox.some((o) => o.msgId === item.msgId)) return this.flushOutbox()
      setTimeout(() => this.flushOutbox(), delayMs) // 只看队首，队列已经前进了也不碍事
    }

    void (async () => {
      // 队首未到重试时间：定时到点再冲
      if (item.nextAt > this.wallNow()) {
        this.flushing = false
        const delay = item.nextAt - this.wallNow()
        setTimeout(() => this.flushOutbox(), delay)
        return
      }
      if (!item.attempts) item.firstAt = this.wallNow()
      try {
        const kb = item.ask?.kb && this.options.askKb
        const res = (await Promise.race([
          kb ? kb(item) : this.client.wsRequest('msg.send', {
            id: item.msgId,
            conv_id: item.convId,
            kind: item.kind,
            content: item.content,
            hlc: item.hlc,
            ...(item.ask?.model_id && { model_id: item.ask.model_id }),
          }),
          new Promise<never>((_, reject) => setTimeout(() => reject(new Error('send-timeout')), this.options.sendTimeoutMs ?? 5000)),
        ])) as { seq: number; hlc: string; created_at: string; content: unknown }
        if (gen !== this.gen) return
        // 成功：记下 seq/hlc/created_at，用服务端 content 替换本地内容，推进本地 HLC
        // 重发得到的是第一次的结果，带着原文：响应丢失之后已经撤回的，不写回来
        let stored = false
        await this.exclusive(async () => {
          const msg = await this.store.getMessage(item.convId, item.msgId)
          if (!msg || gen !== this.gen) return
          stored = true
          await this.store.putMessage({
            ...msg,
            seq: res.seq,
            hlc: res.hlc,
            created_at: res.created_at,
            content: msg.recalled ? undefined : res.content,
            local: undefined,
          })
        })
        if (gen !== this.gen) return
        if (stored) {
          const conv = await this.store.getConversation(item.convId)
          await this.advanceAfterSend(conv, item.convId, res.seq)
          this.hlc.recv(res.hlc)
          this.events.emit('messages', item.convId)
          // 发出这条消息的连接收不到它的 msg.push：会话列表的“最后一条”在这里更新
          await this.exclusive(async () => {
            const now = await this.store.getConversation(item.convId)
            const sent = await this.store.getMessage(item.convId, item.msgId)
            if (!now || !sent) return
            const last = lastMessageOf(now) // 后面还排着自己发的：仍显示最晚的那条
            if (res.seq <= now.max_seq) {
              // 重发得到的是以前的序号，后面可能已经有别人的：列表上还是没发出去的那一份，先换掉，再取真正的最后一条
              if (last?.id !== sent.id || (now.last_msg as StoredMessage).seq !== undefined) return
              await this.store.putConversation({ id: item.convId, last_msg: sent })
              this.events.emit('conversations', undefined)
              void this.refetchConversation(item.convId) // 自己会排队，这里不能等
              return
            }
            const newer = !last || last.id === sent.id || compareMessageOrder(last, sent) < 0
            await this.store.putConversation({ id: item.convId, max_seq: res.seq, ...(newer ? { last_msg: sent } : {}) })
            this.events.emit('conversations', undefined)
          })
          void this.keepListed(item.convId).catch(() => {})
          if (gen !== this.gen) return
        }
        this.dequeue(item)
        this.flushing = false
        this.events.emit('sendState', { convId: item.convId, msgId: item.msgId, status: 'sent' })
        this.flushOutbox()
      } catch (e) {
        if (gen !== this.gen) return
        if (e instanceof ApiError && item.ask) return finish('failed', e.msg)
        if (e instanceof WsRequestError) {
          // 能发消息的应用会话只有 AI 对话；旧版本存下的提问没有 ask，按会话认
          const isAsk = !!item.ask || (await this.store.getConversation(item.convId))?.type === 'app'
          if (gen !== this.gen) return
          if (isAsk) {
            finish('failed', e.message)
            return
          }
          if (e.code === 'rate_limited') {
            const wait = (Number(e.details?.retry_after ?? 1) || 1) * 1000
            retryLater(wait, false)
            return
          }
          finish('failed', stickerSizeError(e.details) ?? e.message) // 服务端明确拒绝或出错了：不自动重发，不挡着后面的（ws.md「发送」）
          return
        }
        // 超时/连接中断：5 秒后同 id 重发；从第一次发出算满 2 分钟仍没成功标失败
        retryLater(5000, this.wallNow() - item.firstAt >= (this.options.sendGiveUpMs ?? 120_000))
      }
    })()
  }

  // ---- 已读 ----

  /** 消息进入可见区域时上报：同会话 1 秒节流，取可见的最大序号。 */
  markRead(convId: number, upToSeq: number): void {
    const current = this.pendingMarks.get(convId) ?? 0
    const next = Math.max(current, upToSeq)
    this.pendingMarks.set(convId, next)
    if (this.markTimers.has(convId)) return
    this.markTimers.set(
      convId,
      setTimeout(() => void this.flushMark(convId), 1000),
    )
  }

  /** 离开会话/标签页隐藏时补报最后一次。 */
  async flushMark(convId: number): Promise<void> {
    const timer = this.markTimers.get(convId)
    if (timer) clearTimeout(timer)
    this.markTimers.delete(convId)
    const seq = this.pendingMarks.get(convId)
    if (!seq) return
    this.pendingMarks.delete(convId)
    // 失败不重试（下一个可见事件会再上报更大的序号）
    await this.markReadNow(convId, seq)
  }

  /** 马上上报已读，返回有没有报成；没报成的由调用方决定要不要再报。 */
  async markReadNow(convId: number, seq: number): Promise<boolean> {
    try {
      const res = (await this.client.wsRequest('read.mark', { conv_id: convId, read_seq: seq })) as ReadMarkResponse
      await this.putRead(convId, res)
      return true
    } catch {
      return false
    }
  }

  async flushMarks(): Promise<void> {
    for (const convId of [...this.pendingMarks.keys()]) await this.flushMark(convId)
  }

  // ---- 撤回 ----

  /** 撤回：发送者时限内或群主/群管理员随时；成功后本地原消息替换为撤回提示。 */
  async recallMessage(convId: number, msgId: string): Promise<void> {
    const res = (await this.client.wsRequest('msg.recall', { conv_id: convId, msg_id: msgId })) as {
      recalled: { by_kind?: string; by: number; at: string }
    }
    await this.exclusive(async () => void (await this.markRecalled(convId, msgId, res.recalled)))
  }

  // ---- 卡片更新（open.md「event.push · card_updated」）----

  /** 整体换掉卡片内容：位置、未读都不变，不提醒；已撤回的不理。没打开过的会话消息还没拉到本地，列表里的摘要照样要换。 */
  private putCard(convId: number, msgId: string, content: unknown): Promise<void> {
    return this.exclusive(async () => {
      const stale = (m: StoredMessage | undefined): m is StoredMessage =>
        m?.kind === 'card' && !m.recalled && !!content && JSON.stringify(m.content) !== JSON.stringify(content)
      const msg = await this.store.getMessage(convId, msgId)
      if (stale(msg)) {
        await this.store.putMessage({ ...msg, content })
        this.events.emit('messages', convId)
      }
      const last = (await this.store.getConversation(convId))?.last_msg as StoredMessage | undefined
      if (last?.id !== msgId || !stale(last)) return
      await this.store.putConversation({ id: convId, last_msg: { ...last, content } })
      this.events.emit('conversations', undefined)
    })
  }

  /** 推送可能丢：屏幕上的卡片重新取一次，换成最新内容。取的同时又推来更新的，以推送为准。 */
  async refreshCards(convId: number, fetch: () => Promise<StoredMessage[]>): Promise<void> {
    const [gen, since] = [this.gen, this.cardTick]
    const list = await fetch()
    if (gen !== this.gen) return
    for (const m of list) if ((this.cardPushes.get(m.id) ?? 0) <= since) await this.putCard(convId, m.id, m.content)
  }

  /** 从本机去掉一个没有写入过消息的会话，连同没发出去的提问：移除记的序号是 0，和没移除分不开。 */
  dropEmptyConversation(convId: number): Promise<void> {
    return this.exclusive(async () => {
      if ((await this.store.getConversation(convId))?.max_seq) return
      for (const item of this.outbox.filter((o) => o.convId === convId)) this.dequeue(item)
      for (const msg of await this.store.listMessages(convId)) await this.store.removeMessage(convId, msg.id)
      await this.store.removeConversation(convId)
      this.events.emit('conversations', undefined)
      this.flushOutbox() // 去掉的可能正排在队首等着重试
    })
  }

  // ---- 置顶/免打扰（设置本身经 REST PATCH，由 im-web-main 调；这里提供本地应用） ----

  /** conv_settings 推送（多端同步）已在 handleEvent 应用；本地修改后直接调用本方法保持一致。hidden：这次是从列表移除。 */
  applyLocalConvSettings(convId: number, settings: { pinned: boolean; muted: boolean; hidden_seq: number }, hidden = false): void {
    if (hidden && !settings.hidden_seq) this.hiddenEmpty.add(convId)
    this.handleEvent({ kind: 'conv_settings', conv_id: convId, ...settings })
  }
}
