/** 测试用的一套终端和服务端：FakeServer 按 docs/api 处理用到的几种请求，terminal() 组装出一台桌面端。 */
import type { ConvMember, Frame, MsgQuote, OfflineSyncItem, OfflineSyncResult } from '@im/protocol'
import type { ImClient, ImState } from '../client'
import { compareMessageOrder, encodeHlc, HlcClock, parseHlc } from '../hlc'
import { messageSummary } from '../present'
import { createMemorySyncStore, type StoredConversation, type StoredMessage, type SyncStore } from '../store-adapter'
import { SyncEngine } from '../sync'
import { uuid7 } from '../uuid7'
import { DirectEngine } from './direct'
import { decodeRaw } from './message'
import { FakeLink, FakeNet } from './test-link'

/** 用到的几种请求的字段合在一起。 */
interface Req {
  id: string
  conv_id: number
  after_seq: number
  limit: number
  read_seq: number
  items: OfflineSyncItem[]
}

export interface TestConv {
  id: number
  type: string
  members: Array<{ id: number; role?: string }>
  mute_all?: boolean
}

export class FakeServer {
  readonly net = new FakeNet()
  readonly terminals: Terminal[] = []
  readonly msgs = new Map<number, StoredMessage[]>()
  readonly reads: Array<{ user: number; conv_id: number; read_seq: number }> = []
  /** 每一批 sync.offline 的条数。 */
  readonly batches: number[] = []
  /** 同正式的桌面端：对账后在后台拉齐各个会话。要看没拉齐时怎样的用例不开。 */
  prefetch = false
  /** 有没有回应；为 false 时请求一直挂着（断开时才失败）。 */
  answers = true
  /** 续期签发的证书从什么时候起有效：序列号 → 毫秒；没有记的不查。 */
  readonly validFrom = new Map<string, number>()
  /** 补传时对某条消息的特别处理。 */
  judge: ((item: OfflineSyncItem, id: string) => Partial<OfflineSyncResult> | undefined) | undefined

  constructor(readonly convs: TestConv[]) {}

  list(convId: number): StoredMessage[] {
    let list = this.msgs.get(convId)
    if (!list) this.msgs.set(convId, (list = []))
    return list
  }

  conv(c: TestConv, userId: number): StoredConversation {
    const list = this.list(c.id)
    const peer = c.type === 'direct' ? c.members.find((m) => m.id !== userId) : undefined
    const read = Math.max(0, ...this.reads.filter((r) => r.user === userId && r.conv_id === c.id).map((r) => r.read_seq))
    return {
      id: c.id, type: c.type, max_seq: list.length, status: 'active', ...(c.mute_all ? { mute_all: true } : {}), joined_seq: 0, read_seq: read,
      unread: list.filter((m) => m.seq! > read && m.sender_id !== userId).length,
      mention_seq: list.filter((m) => (m.content as { mentions?: number[] } | undefined)?.mentions?.includes(userId)).at(-1)?.seq,
      ...(peer ? { peer_user: { id: peer.id, display_name: `用户${peer.id}` } } : {}),
      ...(c.type === 'group' ? { name: `群${c.id}`, member_count: c.members.length } : {}),
      ...(list.length ? { last_msg: list.at(-1) } : {}),
    }
  }

  /** 成员变化的系统消息；改名单由调用的人先做，被移出的人自己也收得到这一条。 */
  event(convId: number, event: string, userIds: number[], also: number[] = []): void {
    const members = this.convs.find((c) => c.id === convId)!.members
    const gone = also.map((id) => ({ id }))
    members.push(...gone)
    this.add({
      conv_id: convId, id: uuid7(), sender_kind: 'system', sender_id: 0, kind: 'system', origin: 'online',
      content: { event, actor_id: 0, user_ids: userIds }, hlc: encodeHlc({ millis: Date.now(), counter: 0 }),
    } as unknown as StoredMessage)
    members.splice(members.length - gone.length)
  }

  /** 入库并推给在线的成员。 */
  add(msg: StoredMessage): StoredMessage {
    const list = this.list(msg.conv_id)
    const stored = { ...msg, seq: list.length + 1, created_at: new Date().toISOString() }
    list.push(stored)
    const members = this.convs.find((c) => c.id === msg.conv_id)!.members
    for (const t of this.terminals) if (t.up && members.some((m) => m.id === t.userId)) t.push({ t: 'msg.push', d: stored })
    return stored
  }

  handle(userId: number, t: string, d: Req): unknown {
    switch (t) {
      case 'sync.convs':
        return { items: this.convs.filter((c) => c.members.some((m) => m.id === userId)).map((c) => this.conv(c, userId)) }
      case 'sync.msgs':
        return { items: this.list(d.conv_id).filter((m) => m.seq! > d.after_seq).slice(0, d.limit), has_more: this.list(d.conv_id).length > d.after_seq + d.limit }
      case 'msg.send': {
        const known = this.list(d.conv_id).find((m) => m.id === d.id)
        return known ?? this.add({ ...d, sender_kind: 'user', sender_id: userId, origin: 'online' } as unknown as StoredMessage)
      }
      case 'read.mark':
        this.reads.push({ user: userId, conv_id: d.conv_id, read_seq: d.read_seq })
        return { read_seq: d.read_seq, unread: this.list(d.conv_id).filter((m) => m.seq! > d.read_seq && m.sender_id !== userId).length }
      case 'sync.offline':
        return { results: this.offline(d.items) }
      default:
        return {}
    }
  }

  private offline(items: OfflineSyncItem[]): OfflineSyncResult[] {
    this.batches.push(items.length)
    return items.map((item) => {
      const m = decodeRaw(item.raw)!
      const taken = [...this.msgs.values()].flat().find((x) => x.id === m.id)
      const known = taken?.conv_id === m.conv_id && taken.sender_id === m.sender_id ? taken : undefined
      const content = structuredClone(m.content) as { file?: Record<string, unknown>; quote?: MsgQuote }
      // 同服务端：找不到、或者不是签名里写的那个人发的，去掉引用
      const quoted = this.list(m.conv_id).find((x) => x.id === content.quote?.msg_id && (content.quote?.sender_id ?? x.sender_id) === x.sender_id)
      if (quoted) content.quote = { msg_id: quoted.id, seq: quoted.seq, sender_kind: quoted.sender_kind, sender_id: quoted.sender_id, kind: quoted.kind, summary: messageSummary(quoted) }
      else delete content.quote
      // 同服务端的 FileRef：没有 sha256
      if (content.file) content.file = { id: item.file_id ?? 0, name: content.file.name, size: content.file.size, mime: content.file.mime }
      const special = this.judge?.(item, m.id)
      if (special) return { id: m.id, result: 'rejected', conv_id: m.conv_id, ...special }
      if (taken && !known) return { id: m.id, result: 'rejected', conv_id: m.conv_id, reason: 'id_conflict' }
      if (known && item.file_id && (known.content as { file?: { id: number } }).file?.id === 0) {
        known.content = content
        return { id: m.id, result: 'exists', conv_id: m.conv_id, seq: known.seq, hlc: known.hlc, file_attached: true }
      }
      // 同真实服务端：先去重，再查消息时间在不在证书有效期内
      if (!known && parseHlc(m.hlc).millis < (this.validFrom.get(m.cert_serial) ?? 0)) return { id: m.id, result: 'rejected', conv_id: m.conv_id, reason: 'cert_expired' }
      const saved = known ?? this.add({ conv_id: m.conv_id, id: m.id, sender_kind: 'user', sender_id: m.sender_id, kind: m.kind, content, hlc: m.hlc, origin: 'p2p' })
      return { id: m.id, result: known ? 'exists' : 'created', conv_id: m.conv_id, seq: saved.seq, hlc: saved.hlc }
    })
  }
}

export class Terminal {
  readonly link: FakeLink
  readonly client: ImClient
  readonly sync: SyncEngine
  readonly direct: DirectEngine
  readonly contacts: Set<number>
  state: ImState = 'connecting'
  gate: (() => boolean) | undefined
  private readonly onState = new Set<(s: ImState) => void>()
  private readonly onPushCbs = new Set<(f: Frame) => void>()
  private dropped: Array<(e: Error) => void> = []

  constructor(
    readonly server: FakeServer,
    readonly userId: number,
    readonly deviceId = `dv_${userId}`,
    /** 同桌面端：退出时只关库、不清空。 */
    readonly store: SyncStore = { ...createMemorySyncStore(compareMessageOrder), close: async () => undefined },
    /** 这台电脑的时钟比服务端快多少毫秒。 */
    readonly skew = 0,
  ) {
    const now = () => Date.now() + skew
    this.link = new FakeLink(server.net, { user_id: userId, device_id: deviceId })
    this.contacts = new Set(server.convs.flatMap((c) => c.members.map((m) => m.id)))
    const members = async (convId: number) => ({
      items: server.convs.find((c) => c.id === convId)!.members.map((m) => ({ user: { id: m.id, display_name: `用户${m.id}` }, role: m.role ?? 'member' }) as ConvMember),
    })
    const current = (): ImState => this.state
    this.client = {
      get state() {
        return current()
      },
      user: { id: userId, username: '', display_name: '' },
      deviceId,
      onStateChange: (cb: (s: ImState) => void) => (this.onState.add(cb), () => this.onState.delete(cb)),
      onPush: (cb: (f: Frame) => void) => (this.onPushCbs.add(cb), () => this.onPushCbs.delete(cb)),
      setResyncGate: (g: () => boolean) => (this.gate = g),
      resyncDone: () => this.set('online'),
      convs: { members },
      rest: {
        get: async () => ({}),
        post: async () => ({ cert: `s-${deviceId}`, chain: [], renew_after: '2098-12-25T00:00:00Z' }),
      },
      wsRequest: (t: string, d: Req) => {
        if (!this.up) return Promise.reject(new Error('连接未就绪'))
        if (!server.answers) return new Promise((_, reject) => this.dropped.push(reject))
        return new Promise((resolve, reject) => {
          this.dropped.push(reject)
          Promise.resolve(server.handle(userId, t, d)).then((res) => resolve(JSON.parse(JSON.stringify(res))), reject)
        })
      },
    } as unknown as ImClient
    this.sync = new SyncEngine({ client: this.client, store: this.store, hlc: new HlcClock({ node: deviceId, now }), prefetch: server.prefetch, fetchConversation: async (id) => server.conv(server.convs.find((c) => c.id === id)!, userId) })
    this.direct = new DirectEngine({ client: this.client, sync: this.sync, link: this.link, isContact: (id) => this.contacts.has(id), random: () => 0, now })
    server.terminals.push(this)
  }

  get up(): boolean {
    return this.state === 'online' || this.state === 'resyncing'
  }

  push(frame: Frame): void {
    for (const cb of this.onPushCbs) cb(JSON.parse(JSON.stringify(frame)))
  }

  set(state: ImState): void {
    if (this.state === state) return
    this.state = state
    if (!this.up) for (const reject of this.dropped.splice(0)) reject(new Error('连接已关闭'))
    for (const cb of [...this.onState]) cb(state)
  }

  /** 登录并上线，收到地址表。 */
  async login(): Promise<this> {
    this.set('online')
    this.sync.start()
    await this.direct.start()
    this.peersPush()
    return this
  }

  peersPush(): void {
    const peers = this.server.terminals.filter((t) => t !== this).map((t) => this.server.net.peer(t.userId, t.deviceId))
    this.push({ t: 'p2p.peers', d: { full: true, part: 1, parts: 1, peers, generated_at: String(Math.random()) } })
  }

  /** 关掉客户端再打开：只剩本地库里的，还没有连上。 */
  restart(): Terminal {
    this.set('connecting')
    this.server.terminals.splice(this.server.terminals.indexOf(this), 1)
    void this.direct.stop()
    this.sync.stop()
    return new Terminal(this.server, this.userId, this.deviceId, this.store, this.skew)
  }

  /** 服务端不可达满 30 秒 / 恢复。 */
  down(): void {
    this.set('reconnecting')
    this.set('degraded')
  }

  back(): void {
    this.set(this.gate?.() ? 'resyncing' : 'online')
  }

  async texts(convId: number): Promise<string[]> {
    return (await this.sync.listMessages(convId)).map((m) => (m.content as { text: string }).text)
  }

  /** 会话列表上显示的：未读数，有没有“有人@我”。 */
  async badge(convId: number): Promise<[number, boolean]> {
    const c = await this.sync.getConversation(convId)
    return [(c?.unread ?? 0) + (c?.unread_local ?? 0), !!c?.mention_local || (c?.mention_seq ?? 0) > (c?.read_seq ?? 0)]
  }

  async last(convId: number): Promise<StoredMessage> {
    return (await this.sync.listMessages(convId)).at(-1)!
  }
}
