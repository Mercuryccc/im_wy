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
 *   重发；rate_limited 按 retry_after 等待；断线暂停、重连并完成对账后按序重发；
 * - 已读：read.mark 同会话 1 秒节流、离开时补报；read.push 的 self 覆盖本地
 *   已读与未读（多端同步）、members 更新成员已读表；
 * - conv_settings 多端同步置顶/免打扰/从列表移除；msg_remind 强提醒
 *   （本人已读则不弹，同一条消息 30 分钟内不重复提醒）；retention 删本地缓存。
 */
import type { Frame, SystemContent } from '@im/protocol'
import { compareMessageOrder, HlcClock } from './hlc'
import { uuid7 } from './uuid7'
import type { ImClient } from './client'
import { WsRequestError } from './ws'
import type {
  MemberRead,
  StoredConversation,
  StoredMessage,
  SyncStore,
} from './store-adapter'
import { createMemorySyncStore } from './store-adapter'

export interface SyncEngineOptions {
  client: ImClient
  /** 打开会话时拉取的消息页大小（默认 200）。 */
  pageSize?: number
  store?: SyncStore
  hlc?: HlcClock
  /** 未消息会话详情时取会话对象（GET /api/v1/convs/{id}），由应用层提供。 */
  fetchConversation?: (convId: number) => Promise<StoredConversation>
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

type Events = {
  conversations: void
  messages: number
  sendState: SendStateChange
  remind: RemindEvent
  retention: { messages_before: string | null; files_before: string | null }
  orgChanged: void
  stickersChanged: void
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

/** 发送队列里不能自动重试的错误码（其他码按 5 秒/超时规则重试）。 */
const NON_RETRYABLE_SEND_CODES = new Set([
  'invalid_request',
  'not_found',
  'not_member',
  'forbidden',
  'conv_muted',
  'peer_disabled',
  'conflict',
])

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

export class SyncEngine {
  private readonly client: ImClient
  readonly store: SyncStore
  readonly hlc: HlcClock
  private readonly options: SyncEngineOptions
  private readonly events = emitter<Events>()

  private myId = 0
  private openedConvId = 0
  private started = false
  /** start/stop 的代数：登出后仍在飞行中的对账、补拉、发送结果一律丢弃。 */
  private gen = 0
  private offs: Array<() => void> = []
  private reconciling: Promise<void> | undefined
  /** 拉取中的会话（防止重复补拉）。 */
  private readonly filling = new Set<number>()
  /** 缺口期间提前到达的消息。 */
  private readonly early = new Map<number, StoredMessage[]>()
  /** 未读数已由服务端算到的序号（会话 → 会话对象取到时的 max_seq）：只有更新的消息才在本地加未读。 */
  private readonly countedTo = new Map<number, number>()
  /** 入库排队：查重、未读数和会话资料是先读后写，补拉和推送同时到时不能交错。 */
  private applying: Promise<void> = Promise.resolve()
  private readonly outbox: Array<{ msgId: string; convId: number; kind: string; content: unknown; hlc: string; firstAt: number; nextAt: number; attempts: number; retryTimer?: ReturnType<typeof setTimeout> }> = []
  private flushing = false
  /** 发送队列的重试计时用墙钟（与 HLC 的注入时间源无关；测试的 fake timers 会推进它）。 */
  private readonly wallNow = (): number => Date.now()
  private readonly pendingMarks = new Map<number, number>()
  private readonly markTimers = new Map<number, ReturnType<typeof setTimeout>>()
  private readonly remindedWall = new Map<string, number>()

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

  // ---- 生命周期 ----

  start(): void {
    if (this.started) return
    this.started = true
    this.myId = this.client.user?.id ?? 0
    this.offs.push(this.client.onPush((frame) => this.handlePush(frame)))
    this.offs.push(
      this.client.onStateChange((state) => {
        if (state === 'online') {
          void this.reconcile()
        } else if (state === 'reconnecting' || state === 'degraded') {
          // 断线：队列暂停（flush 在 reconcile 后触发）
        }
      }),
    )
    if (this.client.state === 'online') void this.reconcile()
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
    this.countedTo.clear()
    this.pendingMarks.clear()
    this.markTimers.clear()
    this.remindedWall.clear()
    this.filling.clear()
    this.openedConvId = 0
    this.reconciling = undefined
    this.flushing = false
    void (this.store.close ? this.store.close() : this.store.clear())
  }

  // ---- 会话列表 ----

  /** 会话列表（已按置顶 + 最后一条消息倒序；hidden 的会话不出现）。 */
  async listConversations(): Promise<StoredConversation[]> {
    const all = await this.store.listConversations()
    return all
      .filter((c) => !(c.hidden_seq !== undefined && c.max_seq <= c.hidden_seq))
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

  /** 认证成功后对账：sync.convs 替换会话资料 → 冲洗发送队列 → 补齐打开的会话。 */
  async reconcile(): Promise<void> {
    if (this.reconciling) return this.reconciling
    const gen = this.gen
    this.reconciling = (async () => {
      try {
        const res = (await this.client.wsRequest('sync.convs', {})) as { items: StoredConversation[] }
        if (gen !== this.gen) return
        const remote = new Set<number>()
        for (const conv of res.items) {
          remote.add(conv.id)
          this.countedTo.set(conv.id, conv.max_seq)
          await this.store.putConversation(conv)
          await this.store.setReadSeq(conv.id, conv.read_seq ?? 0, conv.unread)
        }
        // 本地有、响应里没有的会话从列表移除（桌面端本地消息保留）
        for (const c of await this.store.listConversations()) {
          if (!remote.has(c.id)) await this.store.removeConversation(c.id)
        }
        this.events.emit('conversations', undefined)
        this.flushOutbox()
        // 补拉中又断线：重连后再对账、再补
        if (this.openedConvId) this.ensureFilled(this.openedConvId).catch(() => {})
      } catch {
        // 对账失败：连接状态变化后会再触发
      } finally {
        if (gen === this.gen) this.reconciling = undefined
      }
    })()
    return this.reconciling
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

  private async ensureFilled(convId: number): Promise<void> {
    if (this.filling.has(convId)) return
    this.filling.add(convId)
    try {
      const conv = await this.store.getConversation(convId)
      const localMax = await this.store.getLocalMaxSeq(convId)
      if (localMax !== undefined) {
        // 本地有消息：已是最新就不拉，否则从 local_max 补缺口
        if (conv && localMax >= conv.max_seq) return
        await this.pullMessages(convId, localMax)
        return
      }
      // 本地还没有消息：浏览器端只拉最近一页（桌面端预取逻辑在 im-desktop-store）
      await this.pullMessages(convId, this.latestPageStart(conv))
    } finally {
      this.filling.delete(convId)
    }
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
    const localMax = (await this.store.getLocalMaxSeq(convId)) ?? this.latestPageStart(conv)
    if (conv && seq > localMax + 1) {
      // 补拉失败时 local_max_seq 不动，下一次推送或打开会话再补
      this.pullMessages(convId, localMax).catch(() => {})
      return
    }
    await this.store.setLocalMaxSeq(convId, seq)
  }

  private async pullMessages(convId: number, afterSeq: number): Promise<void> {
    let after = afterSeq
    for (;;) {
      const res = (await this.client.wsRequest('sync.msgs', {
        conv_id: convId,
        after_seq: after,
        limit: 200,
      })) as { items: StoredMessage[]; has_more: boolean }
      for (const msg of res.items) {
        await this.applyMessage(msg)
      }
      const last = res.items.at(-1)
      if (last?.seq !== undefined) {
        after = last.seq
        await this.store.setLocalMaxSeq(convId, after)
      }
      if (!res.has_more) break
    }
    this.events.emit('messages', convId)
  }

  // ---- 推送处理 ----

  private handlePush(frame: Frame): void {
    if (!this.started) return
    const d = frame.d as Record<string, unknown> | undefined
    if (!d) return
    switch (frame.t) {
      case 'msg.push':
        // 取会话或补拉失败（多半是断线）：local_max_seq 没动，重连对账后再补
        this.handleMsgPush(d as unknown as StoredMessage).catch(() => {})
        return
      case 'read.push':
        void this.handleReadPush(d as unknown as { conv_id: number; self?: { read_seq: number; unread: number }; members?: MemberRead[] })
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
        conv = await this.options.fetchConversation(msg.conv_id)
        if (conv) {
          this.countedTo.set(conv.id, conv.max_seq)
          await this.store.putConversation(conv)
          this.events.emit('conversations', undefined)
        }
      }
      if (!conv) return
    }

    const localMax = (await this.store.getLocalMaxSeq(msg.conv_id)) ?? conv.joined_seq ?? 0
    if (msg.seq !== undefined && msg.seq > localMax + 1) {
      // 缺口：先缓存这条，从 local_max 补拉
      const list = this.early.get(msg.conv_id) ?? []
      list.push(msg)
      this.early.set(msg.conv_id, list)
      await this.pullMessages(msg.conv_id, localMax)
      // 补拉后把提前到达的这条再入库（putMessage 按 id 幂等），并推进 local_max
      let earlyMax = localMax
      for (const m of this.early.get(msg.conv_id) ?? []) {
        await this.applyMessage(m)
        if (m.seq !== undefined && m.seq > earlyMax) earlyMax = m.seq
      }
      this.early.delete(msg.conv_id)
      if (earlyMax > localMax) await this.store.setLocalMaxSeq(msg.conv_id, earlyMax)
      this.events.emit('messages', msg.conv_id)
      return
    }
    if (msg.seq !== undefined && msg.seq <= localMax) {
      // 重复推送丢弃
      return
    }
    await this.applyMessage(msg)
    if (msg.seq !== undefined) await this.store.setLocalMaxSeq(msg.conv_id, msg.seq)
    this.events.emit('messages', msg.conv_id)
  }

  /** 消息入库 + 会话状态联动（未读、mention、last_msg、system 联动）。 */
  private applyMessage(msg: StoredMessage): Promise<void> {
    const gen = this.gen
    const run = this.applying.then(() => (gen === this.gen ? this.storeMessage(msg) : undefined))
    this.applying = run.catch(() => {})
    return run
  }

  private async storeMessage(msg: StoredMessage): Promise<void> {
    // system 的 recall：把原消息替换为撤回提示（撤回人是事件里的 actor，system 消息的 sender_id 恒为 0）
    if (msg.kind === 'system') {
      const content = msg.content as SystemContent | undefined
      if (content?.event === 'recall' && content.msg_id) {
        const orig = await this.store.getMessage(msg.conv_id, content.msg_id)
        if (orig) {
          await this.store.putMessage({
            ...orig,
            content: undefined,
            recalled: { by_kind: content.actor_kind, by: content.actor_id ?? 0, at: msg.created_at ?? '' },
          })
          this.events.emit('messages', msg.conv_id)
        }
      }
    }
    const known = await this.store.getMessage(msg.conv_id, msg.id)
    await this.store.putMessage(msg)
    if (msg.seq !== undefined) {
      const conv = await this.store.getConversation(msg.conv_id)
      if (conv) {
        const update: StoredConversation = { id: msg.conv_id, max_seq: Math.max(conv.max_seq, msg.seq) }
        if (msg.seq >= conv.max_seq) update.last_msg = msg // 补拉到的旧消息不盖掉更新的
        const mine = msg.sender_kind === 'user' && msg.sender_id === this.myId
        const isSystem = msg.sender_kind === 'system'
        const hidden = conv.hidden_seq !== undefined && update.max_seq! <= conv.hidden_seq
        // 拉到的历史、已经入过库的消息都在未读数里了，不再加
        const fresh = msg.seq > this.countedFrom(conv) && known?.seq === undefined
        if (fresh && !mine && !isSystem && msg.recalled === undefined && !hidden) {
          update.unread = (conv.unread ?? 0) + 1
          const content = msg.content as { mentions?: number[]; mention_all?: boolean } | undefined
          if (content?.mentions?.includes(this.myId) || content?.mention_all) {
            update.mention_seq = msg.seq
          }
        }
        await this.store.putConversation(update)
        this.events.emit('conversations', undefined)
      }
    }
    this.events.emit('messages', msg.conv_id)
  }

  private countedFrom(conv: StoredConversation): number {
    let seq = this.countedTo.get(conv.id)
    if (seq === undefined) this.countedTo.set(conv.id, (seq = conv.max_seq)) // 应用层放进来的会话（新建的单聊、群）
    return seq
  }

  private async handleReadPush(d: { conv_id: number; self?: { read_seq: number; unread: number }; members?: MemberRead[] }): Promise<void> {
    if (d.self) {
      // 只增不减；多端的未读数因此同步清零
      const local = (await this.store.getReadSeq(d.conv_id)) ?? 0
      const seq = Math.max(d.self.read_seq, local)
      await this.store.setReadSeq(d.conv_id, seq, d.self.unread)
      const conv = await this.store.getConversation(d.conv_id)
      if (conv) {
        await this.store.putConversation({ ...conv, read_seq: seq, unread: d.self.unread })
        this.events.emit('conversations', undefined)
      }
    }
    if (d.members) {
      await this.store.putMemberReads(d.conv_id, d.members)
      this.events.emit('messages', d.conv_id)
    }
  }

  private handleEvent(d: Record<string, unknown>): void {
    switch (d.kind) {
      case 'conv_settings': {
        void (async () => {
          const conv = await this.store.getConversation(d.conv_id as number)
          if (!conv) return
          await this.store.putConversation({
            ...conv,
            pinned: d.pinned as boolean,
            muted: d.muted as boolean,
            hidden_seq: d.hidden_seq as number,
          })
          this.events.emit('conversations', undefined)
        })()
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
        if (messagesBefore) void this.store.pruneMessagesBefore(messagesBefore)
        this.events.emit('retention', { messages_before: messagesBefore, files_before: d.files_before as string | null })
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

  // ---- 发送队列 ----

  /** 入队一条待发消息：本地先落库显示“发送中”，队列按序冲洗。 */
  async sendMessage(convId: number, kind: string, content: unknown): Promise<string> {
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
      local: { status: 'sending' },
    }
    await this.store.putMessage(msg)
    // 会话列表立刻显示“我：…”，不等服务端确认
    const existing = await this.store.getConversation(convId)
    if (existing) {
      this.countedFrom(existing)
      await this.store.putConversation({ ...existing, last_msg: msg })
      this.events.emit('conversations', undefined)
    }
    this.events.emit('messages', convId)
    this.outbox.push({ msgId: id, convId, kind, content, hlc, firstAt: this.wallNow(), nextAt: this.wallNow(), attempts: 0 })
    this.flushOutbox()
    return id
  }

  /** 手动重发失败的消息：仍用同一个 id，回到队首保持顺序。 */
  resend(convId: number, msgId: string): void {
    const i = this.outbox.findIndex((o) => o.msgId === msgId && o.convId === convId)
    if (i >= 0) return // 已在队列中等待重试
    void (async () => {
      const msg = await this.store.getMessage(convId, msgId)
      if (!msg) return
      this.outbox.unshift({ msgId, convId, kind: msg.kind, content: msg.content, hlc: msg.hlc, firstAt: this.wallNow(), nextAt: this.wallNow(), attempts: 0 })
      await this.store.putMessage({ ...msg, local: { status: 'sending' } })
      this.events.emit('messages', convId)
      this.flushOutbox()
    })()
  }

  private outboxOnline(): boolean {
    return this.client.state === 'online'
  }

  private flushOutbox(): void {
    if (this.flushing || !this.outboxOnline()) return
    const item = this.outbox[0]
    if (!item) return
    this.flushing = true
    const gen = this.gen

    const finish = (status: 'sent' | 'failed', errorMsg?: string) => {
      this.outbox.shift()
      this.flushing = false
      void (async () => {
        if (gen !== this.gen) return
        const msg = await this.store.getMessage(item.convId, item.msgId)
        if (msg) {
          await this.store.putMessage({
            ...msg,
            local: status === 'sent' ? undefined : { status: 'failed', error: errorMsg, failedAt: this.wallNow() },
          })
          this.events.emit('messages', item.convId)
        }
        this.events.emit('sendState', { convId: item.convId, msgId: item.msgId, status, errorMsg })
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
      const timer = setTimeout(() => {
        const idx = this.outbox.findIndex((o) => o.msgId === item.msgId)
        if (idx >= 0) this.flushOutbox()
      }, delayMs)
      // 计时器在队列前进时自动失效（flushOutbox 只看队首）
      void timer
    }

    void (async () => {
      // 队首未到重试时间：定时到点再冲
      if (item.nextAt > this.wallNow()) {
        this.flushing = false
        const delay = item.nextAt - this.wallNow()
        setTimeout(() => this.flushOutbox(), delay)
        return
      }
      try {
        const res = (await Promise.race([
          this.client.wsRequest('msg.send', {
            id: item.msgId,
            conv_id: item.convId,
            kind: item.kind,
            content: item.content,
            hlc: item.hlc,
          }),
          new Promise<never>((_, reject) => setTimeout(() => reject(new Error('send-timeout')), this.options.sendTimeoutMs ?? 5000)),
        ])) as { seq: number; hlc: string; created_at: string; content: unknown }
        if (gen !== this.gen) return
        // 成功：记下 seq/hlc/created_at，用服务端 content 替换本地内容，推进本地 HLC
        const msg = await this.store.getMessage(item.convId, item.msgId)
        if (msg) {
          const sent: StoredMessage = {
            ...msg,
            seq: res.seq,
            hlc: res.hlc,
            created_at: res.created_at,
            content: res.content,
            local: undefined,
          }
          await this.store.putMessage(sent)
          const conv = await this.store.getConversation(item.convId)
          await this.advanceAfterSend(conv, item.convId, res.seq)
          this.hlc.recv(res.hlc)
          this.events.emit('messages', item.convId)
          // 发出这条消息的连接收不到它的 msg.push：会话列表的“最后一条”在这里更新
          if (conv && res.seq > conv.max_seq) {
            await this.store.putConversation({ ...conv, max_seq: res.seq, last_msg: sent })
            this.events.emit('conversations', undefined)
          }
        }
        this.outbox.shift()
        this.flushing = false
        this.events.emit('sendState', { convId: item.convId, msgId: item.msgId, status: 'sent' })
        this.flushOutbox()
      } catch (e) {
        if (gen !== this.gen) return
        if (e instanceof WsRequestError) {
          if (e.code === 'rate_limited') {
            const wait = (Number(e.details?.retry_after ?? 1) || 1) * 1000
            retryLater(wait, false)
            return
          }
          if (NON_RETRYABLE_SEND_CODES.has(e.code)) {
            finish('failed', e.message)
            return
          }
          retryLater(5000, false)
          return
        }
        // 超时/连接中断：5 秒后同 id 重发；2 分钟仍没成功标失败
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
    try {
      const res = (await this.client.wsRequest('read.mark', { conv_id: convId, read_seq: seq })) as {
        read_seq: number
        unread: number
      }
      await this.store.setReadSeq(convId, res.read_seq, res.unread)
      const conv = await this.store.getConversation(convId)
      if (conv) {
        await this.store.putConversation({ ...conv, read_seq: res.read_seq, unread: res.unread })
        this.events.emit('conversations', undefined)
      }
    } catch {
      // 失败不重试（下一个可见事件会再上报更大的序号）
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
    const orig = await this.store.getMessage(convId, msgId)
    if (orig) {
      await this.store.putMessage({ ...orig, content: undefined, recalled: res.recalled })
      this.events.emit('messages', convId)
    }
  }

  // ---- 置顶/免打扰（设置本身经 REST PATCH，由 im-web-main 调；这里提供本地应用） ----

  /** conv_settings 推送（多端同步）已在 handleEvent 应用；本地修改后直接调用本方法保持一致。 */
  applyLocalConvSettings(convId: number, settings: { pinned: boolean; muted: boolean; hidden_seq: number }): void {
    this.handleEvent({ kind: 'conv_settings', conv_id: convId, ...settings })
  }
}
