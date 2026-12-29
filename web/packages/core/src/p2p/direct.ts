/**
 * 降级直连的收发（docs/design/降级状态机.md §3–§6）：进入降级后广播、探测、把排队的消息改走直连，
 * 发件箱重试；收到的消息查过才入库。恢复后的补传见 resync.ts。
 *
 * 没补传的消息都在本地库里（p2p.state 为 pending），发件箱只是它们的投递进度，进入降级时从本地库重建。
 */
import type { Frame, P2PPeer } from '@im/protocol'
import { isConnected, type ImClient, type ImState } from '../client'
import { uuid7 } from '../uuid7'
import type { StoredConversation, StoredMessage } from '../store-adapter'
import { sameDirect, type DirectSender, type OutgoingMessage, type SyncEngine } from '../sync'
import { parseHlc } from '../hlc'
import { DirectFiles, type DirectInbox } from './files'
import { MessageRate } from './limits'
import { DirectError, type DirectLink, type DirectRequest } from './link'
import { decodeRaw, encodeRaw, identityMatches, sendProblem, signedContent, toStored, type ConvContext } from './message'
import { Reach } from './reach'
import { Resync } from './resync'
import { Trust } from './trust'

export const FrameP2PMsg = 'p2p.msg'
/** 同时投递的上限（群聊逐一发送）。 */
const MAX_PARALLEL = 32
/** 降级期间看过的消息在本地库里的键。 */
const VIEWED_KEY = 'p2p.viewed'
/** 发件箱重试间隔。 */
const RETRY_MS = 30_000
/** 试连一轮的间隔；每一轮再随机错开 0–10 秒。 */
const PROBE_MS = 60_000
const PROBE_JITTER_MS = 10_000
/** 投递结果攒这么久写一次库：几百人的群不用写几百次。 */
const SETTLE_MS = 200

/** 发件箱里的一条：还要发给哪些终端。 */
interface Outgoing {
  id: string
  convId: number
  hlc: string
  raw: string
  sig: string
  todo: Set<string>
  /** 群聊：每台终端只试一次，没发到的等服务端恢复后补发。 */
  once: boolean
}

export interface DirectOptions {
  client: ImClient
  sync: SyncEngine
  link: DirectLink
  /** 本地可见的联系人，没有停用（通讯录）。 */
  isContact: (userId: number) => boolean
  /** 补传前上传这条消息的文件，见 ResyncOptions.upload。 */
  upload?: (msg: StoredMessage) => Promise<number | undefined>
  /** 收到的图片存到哪里（自动取）；返回 undefined 就等用户点。 */
  imagePath?: (msg: StoredMessage) => Promise<string | undefined>
  /** 存自动收到的图片的目录：看还放不放得下，删掉不要的。 */
  inbox?: DirectInbox
  random?: () => number
  now?: () => number
}

export class DirectEngine implements DirectSender {
  readonly trust: Trust
  readonly reach: Reach
  readonly link: DirectLink
  readonly resync: Resync
  readonly files: DirectFiles

  private readonly client: ImClient
  private readonly sync: SyncEngine
  private readonly opts: DirectOptions
  private readonly now: () => number
  private readonly listeners = new Set<() => void>()
  private readonly rate = new MessageRate()
  private meId = 0
  private running = false
  /** 本地数据读完了没有：读完之前连上、断开都先不处理。 */
  private loaded = false
  /** 本机的直连端口有没有在监听，最近一次上线时有没有报给服务器（没报的话别人的地址表里没有本机，会拒绝连接）。 */
  private listening = true
  private announced = true
  private degraded = false
  private up = false
  private offs: Array<() => void> = []
  private outbox: Outgoing[] = []
  /** 正在给哪些终端投递。 */
  private readonly draining = new Set<string>()
  /** 还没写进本地库的投递结果：消息 ID → 终端和拒收的原因。 */
  private readonly settled = new Map<string, { convId: number; list: Array<{ user_id: number; device_id: string; code?: string }> }>()
  private settleTimer?: ReturnType<typeof setTimeout>
  private slots = MAX_PARALLEL
  private readonly waiters: Array<() => void> = []
  private retryTimer?: ReturnType<typeof setInterval>
  private probeTimer?: ReturnType<typeof setTimeout>
  /** 降级期间看过的消息：补传完按它上报已读。存在本地库里，重启后接着报。 */
  readonly viewed = new Map<number, Set<string>>()

  constructor(opts: DirectOptions) {
    this.opts = opts
    this.client = opts.client
    this.sync = opts.sync
    this.link = opts.link
    this.now = opts.now ?? (() => Date.now())
    this.reach = new Reach(this.now)
    this.trust = new Trust({ link: opts.link, store: opts.sync.store, rest: opts.client.rest, convs: opts.client.convs, now: this.now, onChange: () => this.changed() })
    this.resync = new Resync({ client: opts.client, sync: opts.sync, viewed: this.viewed, saveViewed: () => this.saveViewed(), upload: opts.upload, sign: (m) => this.resign(m), onRejected: (m) => void this.files.rejected(m.conv_id, m.id), onChange: () => this.changed() })
    this.files = new DirectFiles({
      link: opts.link,
      sync: opts.sync,
      target: (deviceId) => {
        const peer = this.trust.peers.get(deviceId)
        return peer && this.reach.target(peer)
      },
      members: async (convId) => (await this.trust.membersOf(convId))?.items,
      imagePath: opts.imagePath,
      inbox: opts.inbox,
      now: this.now,
      onChange: () => this.changed(),
    })
    this.link.onRequest((req) => this.onRequest(req))
    this.link.onSighting((s) => {
      const peer = this.trust.peers.get(s.device_id)
      if (!this.running || peer?.user_id !== s.user_id) return
      if (this.reach.sighted(s) && this.degraded) this.found(peer)
      this.changed()
    })
  }

  /** 人数、投递进度有变化。 */
  onChange(cb: () => void): () => void {
    this.listeners.add(cb)
    return () => this.listeners.delete(cb)
  }

  private changed(): void {
    for (const cb of this.listeners) cb()
  }

  /** 登录后调用；同步引擎要先 start。 */
  async start(): Promise<void> {
    const deviceId = this.client.deviceId
    this.meId = this.client.user?.id ?? 0
    if (this.running || !this.meId || !deviceId) return
    this.running = true
    this.sync.setDirect(this)
    this.offs = [
      this.client.onStateChange((s) => this.onState(s)),
      this.client.onPush((f) => this.onPush(f)),
      this.sync.onDirect((m) => void this.files.received(m)),
      this.sync.onMembers(({ convId, seq }) => this.trust.wantMembers(convId, seq)),
    ]
    this.client.setResyncGate(() => this.resync.pending)
    await this.trust.load({ user_id: this.meId, device_id: deviceId }).catch((e: unknown) => console.error('读直连的本地数据失败', e))
    const viewed = (await this.sync.store.getMeta(VIEWED_KEY).catch(() => undefined)) as Array<[number, string[]]> | undefined
    for (const [convId, ids] of viewed ?? []) this.viewed.set(convId, new Set([...ids, ...(this.viewed.get(convId) ?? [])]))
    // 上次运行留下的没补传的消息：这次登录时已经在线了，在后台补传
    this.resync.pending ||= (await this.sync.store.listPending()).length > 0
    this.loaded = true
    this.onState(this.client.state)
  }

  /** 退出登录、被下线：断开直连，删掉证书（服务端已经吊销，重新登录再申请）。 */
  async stop(): Promise<void> {
    if (!this.running) return
    this.running = false
    this.loaded = false
    this.up = false
    this.leave()
    for (const off of this.offs) off()
    this.sync.setDirect(undefined)
    this.client.setResyncGate(undefined)
    this.resync.stop()
    this.resync.pending = false
    this.trust.stop()
    this.reach.clear()
    this.rate.clear()
    this.viewed.clear()
    this.listeners.clear()
    await this.link.close(true)
  }

  private onPush(frame: Frame): void {
    void this.trust.onPush(frame)
  }

  private onState(state: ImState): void {
    if (!this.running || !this.loaded) return
    const up = isConnected(state)
    // 补传完由 resyncing 转为 online 不算重新上线：不重复对账，也不丢掉收到一半的地址表
    const changed = up !== this.up
    this.up = up
    if (changed) this.trust.setOnline(up)
    if (up && changed) {
      this.announced = this.listening
      void this.sync.reconcile().then(async () => {
        // 有要补传的，补传时再报
        if (!this.resync.pending) await this.resync.reportRead()
        await this.trust.fillMembers(await this.sync.listConversations())
      })
    }
    if (changed && !up) this.resync.stop()
    if (up && changed && this.resync.pending) void this.flushSettled().then(() => this.resync.run())
    if (state === 'degraded') void this.enter()
    // 断开后还在重连：直连继续（比如降级后点了重试）；其余状态都停
    else if (state !== 'reconnecting' && state !== 'connecting') this.leave()
  }

  active(): boolean {
    return this.degraded && this.trust.ready && !this.unreachable
  }

  /** 别人连得到本机吗：没在监听（端口被占用、没有局域网地址）、或最近一次上线时没报给服务器，都不参与直连。 */
  get unreachable(): 'not_listening' | 'not_announced' | undefined {
    if (!this.listening) return 'not_listening'
    return this.announced ? undefined : 'not_announced'
  }

  archived(msg: StoredMessage): void {
    this.files.archived(msg)
  }

  moved(from: string, msg: StoredMessage): void {
    // 原来的编号以后是别人那条的：看过的不能算到那一条上
    if (this.viewed.get(msg.conv_id)?.delete(from)) void this.saveViewed()
    this.files.moved(from, msg)
  }

  stored(msg: StoredMessage): void {
    this.resync.joined(msg.conv_id, [msg.id])
  }

  merged(old: StoredMessage, msg: StoredMessage): void {
    this.files.merged(old, msg)
    this.resync.joined(msg.conv_id, [msg.id, old.id, old.p2p?.was])
    if (msg.sender_id === this.meId) return
    const seen = this.viewed.get(msg.conv_id) ?? new Set<string>()
    seen.delete(old.id)
    if (!old.p2p?.unread) {
      seen.add(msg.id)
      this.viewed.set(msg.conv_id, seen)
    }
    void this.saveViewed()
    // 这时 msg 还没写进本机，等它写完再报
    void this.sync.gone(msg.conv_id, []).then(() => this.resync.reportRead())
  }

  /** 端口监听的结果有变化；降级中才接上网线的，把排队的消息改走直连。 */
  setListening(on: boolean): void {
    if (this.listening === on) return
    this.listening = on
    if (this.active()) void this.resume()
    this.changed()
  }

  private async enter(): Promise<void> {
    if (this.degraded || !this.running) return
    this.degraded = true
    this.reach.clear()
    void this.link.discover(true)
    this.scheduleProbe(0)
    this.retryTimer = setInterval(() => {
      this.drainAll()
      this.files.retry()
    }, RETRY_MS)
    await this.resume()
    this.changed()
  }

  /** 从本地库重建发件箱，再把发送队列里的改走直连。 */
  private async resume(): Promise<void> {
    if (!this.active()) return
    await this.flushSettled()
    for (const msg of await this.sync.store.listPending()) {
      if (!msg.p2p?.received_at) await this.enqueue(msg, true)
      // 上次没收完的图片接着收
      else if (!msg.p2p?.path) void this.files.received(msg)
    }
    this.drainAll()
    await this.sync.divertOutbox()
  }

  private leave(): void {
    if (!this.degraded) return
    this.degraded = false
    void this.link.discover(false)
    if (this.retryTimer) clearInterval(this.retryTimer)
    if (this.probeTimer) clearTimeout(this.probeTimer)
    this.outbox = []
    this.files.leave()
    void this.flushSettled()
    this.changed()
  }

  // ---- 探测 ----

  private scheduleProbe(delay: number): void {
    this.probeTimer = setTimeout(() => void this.probe(), delay + (this.opts.random ?? Math.random)() * PROBE_JITTER_MS)
  }

  /** 最近没有动静的终端逐个试连；连不上的标记一下，连得上的马上投递。 */
  private async probe(): Promise<void> {
    const quiet = [...this.trust.peers.values()].filter((p) => !this.reach.device(p.device_id))
    const found = new Set(await this.link.probe(quiet.map((p) => this.reach.target(p))).catch(() => []))
    if (!this.degraded) return
    for (const p of quiet) {
      if (found.has(p.device_id)) {
        if (this.reach.ok(p)) this.found(p)
      } else if (!this.reach.device(p.device_id)) this.reach.failed(p) // 开始时都连不上，现在连得上的是试连途中又有了动静
    }
    this.changed()
    this.scheduleProbe(PROBE_MS)
  }

  /** 发现一台终端：把等着它的消息发过去，接着收它那里的文件。 */
  private found(peer: P2PPeer): void {
    this.drain(peer)
    this.files.retry(peer.device_id)
  }

  // ---- 发送 ----

  private async context(conv: StoredConversation | undefined): Promise<ConvContext> {
    const members = conv?.type === 'group' ? (await this.trust.membersOf(conv.id))?.items : undefined
    return { meId: this.meId, conv, members, isContact: this.opts.isContact }
  }

  /** 现在能不能在这个会话里直连发消息；不能时返回原因的 code。 */
  async problem(convId: number, kind = 'text', content: unknown = { text: '' }): Promise<string | undefined> {
    return sendProblem(this.meId, kind, content, await this.context(await this.sync.getConversation(convId)))
  }

  /** 发本机文件（内容里带 sha256 和 path）：只走直连，不进发送队列；发不了时返回 undefined。 */
  async sendFile(convId: number, kind: 'image' | 'file', content: unknown): Promise<string | undefined> {
    const msgId = uuid7()
    return (await this.send({ msgId, convId, kind, content, hlc: this.sync.hlc.now() })) ? msgId : undefined
  }

  async send(out: OutgoingMessage): Promise<boolean> {
    const { cert } = this.trust
    const quoteId = (out.content as { quote?: { msg_id: string } } | undefined)?.quote?.msg_id
    const quoted = quoteId ? await this.sync.store.getMessage(out.convId, quoteId) : undefined
    // 引用要带上那条消息的发送者；本机没有那条的不带引用
    const content = signedContent(out.kind, quoteId ? { ...(out.content as object), quote: quoted && { msg_id: quoteId, sender_id: quoted.sender_id } } : out.content)
    if (!content || !cert || !this.active()) return false
    // 以前没发出去的、之后又换过证书的（“重发”）：服务端只收证书有效期内的消息，直连发了以后存不了档，留在发送队列里
    if (parseHlc(out.hlc).millis < Date.parse(cert.not_before)) return false
    if (await this.problem(out.convId, out.kind, content)) return false
    const signed = { id: out.msgId, conv_id: out.convId, sender_id: this.meId, device_id: cert.device_id, cert_serial: cert.serial, kind: out.kind, content, hlc: out.hlc }
    const raw = encodeRaw(signed)
    if (!raw) return false
    let sig: string
    try {
      sig = await this.link.sign(raw)
    } catch (e) {
      console.error('直连消息签名失败', e)
      return false
    }
    const { path, sealed } = (out.content as { file?: { path?: string; sealed?: true } }).file ?? {}
    const msg = toStored({ v: 1, ...signed }, { raw, sig }, { now: this.now(), quoted })
    if (path) Object.assign(msg.p2p!, { path, sealed, sha256: (content.file as { sha256: string }).sha256 })
    await this.sync.insertDirect(msg)
    this.resync.pending = true
    // 查库、签名的时候恢复了：已经存成直连消息，由补传交给服务端
    if (isConnected(this.client.state)) this.resync.soon()
    if (this.degraded) {
      const item = await this.enqueue(msg)
      for (const id of item?.todo ?? []) this.drain(this.trust.peers.get(id)!)
    }
    return true
  }

  /** 换了编号、或引用的那条换了编号：按原来的内容和时间重新签名。续期沿用同一把密钥，证书序列号照旧；换过设备编号的签不了。 */
  private async resign(msg: StoredMessage): Promise<{ raw: string; sig: string } | undefined> {
    const { cert } = this.trust
    const old = decodeRaw(msg.p2p?.raw)
    if (!cert) throw new Error('还没有直连证书')
    if (old?.device_id !== cert.device_id) return undefined
    const content = old.content as { quote?: { msg_id: string } }
    const quoteId = (msg.content as { quote?: { msg_id: string } } | undefined)?.quote?.msg_id
    const raw = encodeRaw({ ...old, id: msg.id, content: content.quote && quoteId ? { ...content, quote: { ...content.quote, msg_id: quoteId } } : content })
    return raw ? { raw, sig: await this.link.sign(raw) } : undefined
  }

  /** 放进发件箱：单聊发给对方和本人的其他终端，群聊发给全体成员的终端；确认过、拒收过的不再发。 */
  private async enqueue(msg: StoredMessage, resumed = false): Promise<Outgoing | undefined> {
    const { raw, sig, acks = [], refused = [] } = msg.p2p ?? {}
    const conv = await this.sync.getConversation(msg.conv_id)
    // 重新登录换过设备编号的：对方按身份不符拒收，等补传。换了编号还没重新签名的也等
    const signed = resumed ? decodeRaw(raw) : undefined
    if (resumed && (signed?.device_id !== this.trust.cert?.device_id || signed?.id !== msg.id)) return undefined
    if (!raw || !sig || !conv || this.outbox.some((o) => o.id === msg.id)) return undefined
    const group = conv.type === 'group'
    // 群聊只在发出时投递一次：重启后、再次进入降级时不重发
    if (group && resumed) return undefined
    const users = new Set([this.meId])
    if (conv.type === 'direct' && conv.peer_user) users.add(conv.peer_user.id)
    if (group) for (const m of (await this.trust.membersOf(conv.id))?.items ?? []) users.add(m.id)
    const settled = new Set([...acks, ...refused].map((d) => d.device_id))
    const todo = new Set<string>()
    for (const p of this.trust.peers.values()) {
      if (users.has(p.user_id) && !settled.has(p.device_id) && !(group && this.reach.justFailed(p.device_id))) todo.add(p.device_id)
    }
    const item: Outgoing = { id: msg.id, convId: msg.conv_id, hlc: msg.hlc, raw, sig, todo, once: group }
    if (todo.size) this.outbox.push(item)
    return item
  }

  private drainAll(): void {
    const devices = new Set(this.outbox.flatMap((o) => [...o.todo]))
    for (const id of devices) {
      const peer = this.trust.peers.get(id)
      if (peer) this.drain(peer)
    }
  }

  /** 按发送顺序把这台终端该收的逐条发过去；连不上就停，等下次发现它或 30 秒后再来。 */
  private drain(peer: P2PPeer): void {
    if (this.draining.has(peer.device_id)) return
    this.draining.add(peer.device_id)
    void this.drainOne(peer).finally(() => this.draining.delete(peer.device_id))
  }

  private async drainOne(peer: P2PPeer): Promise<void> {
    const id = peer.device_id
    for (;;) {
      const item = this.degraded ? this.outbox.find((o) => o.todo.has(id)) : undefined
      if (!item) return
      await this.acquire()
      try {
        await this.link.request(this.reach.target(peer), FrameP2PMsg, { raw: item.raw, sig: item.sig })
        this.settle(item, peer)
      } catch (e) {
        if (e instanceof DirectError && e.code !== 'busy') this.settle(item, peer, e.code)
        else {
          if (!(e instanceof DirectError)) this.reach.failed(peer)
          for (const o of this.outbox) if (o.once) o.todo.delete(id)
          this.sweep()
          return
        }
      } finally {
        this.release()
      }
    }
  }

  private settle(item: Outgoing, peer: P2PPeer, code?: string): void {
    item.todo.delete(peer.device_id)
    this.reach.ok(peer)
    this.sweep()
    const entry = this.settled.get(item.id) ?? { convId: item.convId, list: [] }
    this.settled.set(item.id, entry)
    entry.list.push({ user_id: peer.user_id, device_id: peer.device_id, code })
    this.settleTimer ??= setTimeout(() => void this.flushSettled(), SETTLE_MS)
  }

  /** 把投递结果写进本地库。 */
  async flushSettled(): Promise<void> {
    if (this.settleTimer) clearTimeout(this.settleTimer)
    this.settleTimer = undefined
    const batch = [...this.settled]
    this.settled.clear()
    for (const [id, { convId, list }] of batch) {
      await this.sync.patchMessage(convId, id, (m) => {
        if (!m.p2p) return undefined
        const acks = [...(m.p2p.acks ?? [])]
        const refused = [...(m.p2p.refused ?? [])]
        for (const { code, ...who } of list) {
          if (code) refused.push({ ...who, code })
          else acks.push(who)
        }
        return { ...m, p2p: { ...m.p2p, ...(acks.length ? { acks } : {}), ...(refused.length ? { refused } : {}) } }
      })
    }
    if (batch.length) this.changed()
  }

  private sweep(): void {
    this.outbox = this.outbox.filter((o) => o.todo.size)
    this.changed()
  }

  private async acquire(): Promise<void> {
    if (this.slots > 0) this.slots -= 1
    else await new Promise<void>((resolve) => this.waiters.push(resolve))
  }

  private release(): void {
    const next = this.waiters.shift()
    if (next) next()
    else this.slots += 1
  }

  /** 单聊里还没有任何一台对方终端确认的消息数（“N 条消息等待对方上线”）。 */
  async waiting(): Promise<Map<number, number>> {
    const out = new Map<number, number>()
    // 本机自己不能直连时，不是在等对方上线
    if (!this.active()) return out
    for (const m of await this.sync.store.listPending()) {
      const other = (d: { user_id: number }): boolean => d.user_id !== this.meId
      // 本人在别的终端发的，由那台终端负责投递
      if (m.p2p?.received_at || m.p2p?.acks?.some(other)) continue
      // 对方拒收了、也没有别的终端可发：不会再送达
      const todo = [...(this.outbox.find((o) => o.id === m.id)?.todo ?? [])].flatMap((id) => this.trust.peers.get(id) ?? [])
      if (m.p2p?.refused?.some(other) && !todo.some(other)) continue
      if ((await this.sync.getConversation(m.conv_id))?.type === 'direct') out.set(m.conv_id, (out.get(m.conv_id) ?? 0) + 1)
    }
    return out
  }

  // ---- 接收 ----

  private async onRequest(req: DirectRequest): Promise<unknown> {
    if (!this.running) throw new DirectError('busy')
    this.reach.ok(req.from)
    if (req.t === FrameP2PMsg) return this.receive(req)
    throw new DirectError('unknown_type')
  }

  /** 收到一条消息：按 §6 的顺序查，全过才入库、确认。 */
  private async receive({ from, d, verified }: DirectRequest): Promise<{ id: string }> {
    // 太快的先不收，对方按“一时处理不了”过一会再发
    if (!this.rate.take(from.user_id, this.now())) throw new DirectError('busy')
    const { raw, sig } = (d ?? {}) as { raw?: string; sig?: string }
    const msg = decodeRaw(raw)
    if (!msg || typeof sig !== 'string') throw new DirectError('bad_format')
    if (!verified || !identityMatches(msg, from)) throw new DirectError('bad_signature')
    // 消息里的时间是发送端自己写的，不能拿来判断吊销：收到时已经在吊销列表里就不收。
    // 原文里的序列号可以是续期前的，连接的证书也要查：不能靠写一个旧的序列号躲过去
    if (this.trust.isRevoked(msg.cert_serial) || this.trust.isRevoked(from.serial)) throw new DirectError('revoked')
    const conv = await this.sync.getConversation(msg.conv_id)
    const problem = sendProblem(msg.sender_id, msg.kind, msg.content, await this.context(conv))
    if (problem) throw new DirectError(problem)
    const now = this.now()
    this.sync.hlc.observe(msg.hlc)
    const quoteId = (msg.content as { quote?: { msg_id: string } }).quote?.msg_id
    const quoted = quoteId ? await this.sync.store.getMessage(msg.conv_id, quoteId) : undefined
    const added = await this.sync.insertDirect(toStored(msg, { raw: raw!, sig }, { now, received: true, quoted }))
    if (!added) {
      const known = await this.sync.store.getMessage(msg.conv_id, msg.id)
      if (!known) throw new DirectError('busy') // 正在退出登录
      // 这个编号在本机是另一条：没有存下，不能确认；等恢复后发送者补传、换编号
      if (!sameDirect(known, msg)) throw new DirectError('id_conflict')
    }
    if (added) this.resync.pending = true
    if (added && isConnected(this.client.state)) this.resync.soon()
    return { id: msg.id }
  }

  private async saveViewed(): Promise<void> {
    // 正在退出、还没读回来时不存，免得盖掉存下的
    if (!this.loaded) return
    await this.sync.store.putMeta(VIEWED_KEY, [...this.viewed].map(([convId, ids]) => [convId, [...ids]])).catch((e: unknown) => console.error('看过的记录没有存下', e))
  }

  /** 会话开着、看得到：记下看过哪些消息，本地未读清零。没在降级时只管直连收到、还没有序号的，其余的照常按序号上报。 */
  async view(convId: number): Promise<void> {
    const all = this.degraded
    if (!this.running || (!all && !(await this.sync.getConversation(convId))?.unread_local)) return
    const list = await this.sync.listMessages(convId)
    const unread = list.filter((m) => m.p2p?.unread)
    const read = (await this.sync.store.getReadSeq(convId)) ?? 0
    const seen = this.viewed.get(convId) ?? new Set()
    const before = this.viewed.has(convId) ? seen.size : -1
    this.viewed.set(convId, seen)
    // 已读位置以前的不用再报
    for (const m of all ? list : unread) if (m.seq === undefined || m.seq > read) seen.add(m.id)
    if (seen.size !== before) await this.saveViewed()
    await this.sync.viewDirect(convId, unread.map((m) => m.id), all)
  }
}
