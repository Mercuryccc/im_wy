/**
 * 在线时为降级做的准备（docs/design/降级状态机.md §2）：设备证书、CA 证书、吊销列表、地址表、群成员名单。
 *
 * 收到推送就写进本地库，启动时读回来，所以服务器不可达时用的是最近一次在线时的那份。
 */
import {
  CARenewCARotated,
  EventCACRL,
  EventCARenew,
  FrameP2PPeers,
  type CACRLEvent,
  type CACertsResponse,
  type CADeviceCertResponse,
  type CARenewEvent,
  type ConvMembersResponse,
  type Frame,
  type P2PPeer,
  type P2PPeersPush,
} from '@im/protocol'
import type { ConvApi } from '../conv-api'
import type { RestClient } from '../rest'
import type { StoredConversation, SyncStore } from '../store-adapter'
import type { DirectCert, DirectLink } from './link'
import type { DirectMember } from './message'

const CRL_KEY = 'p2p.crl'
const membersKey = (convId: number): string => `p2p.members.${convId}`
/** 群成员名单多久重新取一次（平时靠系统消息得知变化）。 */
const MEMBERS_FRESH_MS = 24 * 3600_000
/** 补名单时连着取几个就歇一会：群多的人刚上线时，不一口气把所有群都请求一遍。 */
const MEMBERS_BATCH = 10
const MEMBERS_REST_MS = 5000
/** 两次申请证书至少隔这么久，失败重试也一样（一小时最多 6 次，服务端的上限是 10 次）。 */
const CERT_GAP_MS = 10 * 60_000
/** 一次 setTimeout 最多等一小时，睡眠唤醒后也能及时发现到期。 */
const CHECK_MS = 3600_000

interface Crl {
  crl_number: number
  revoked: Array<{ serial: string }>
}

export interface CachedMembers {
  /** 发请求的时刻；0 是知道成员变了、还没取到新的。 */
  at: number
  /** 发请求时会话的 max_seq：不大于它的成员变化都在里面了。 */
  seq?: number
  items: Array<DirectMember & { name: string }>
}

export interface TrustOptions {
  link: DirectLink
  store: SyncStore
  rest: RestClient
  convs: Pick<ConvApi, 'members'>
  now?: () => number
  /** 地址表、名单有变化（界面更新人数、发件箱重试）。 */
  onChange?: () => void
}

/** 一次取名单的请求：第几个发出的、什么时候、当时会话的 max_seq。发出越晚的内容越新，和谁先回来无关。 */
export interface MembersAsk {
  no: number
  at: number
  seq: number
}

const isActiveGroup = (conv: StoredConversation): boolean => conv.type === 'group' && (conv.status === undefined || conv.status === 'active')

export class Trust {
  /** 地址表：device_id → 终端。 */
  peers = new Map<string, P2PPeer>()
  cert: DirectCert | undefined
  private crl: Crl | undefined
  private readonly members = new Map<number, CachedMembers>()
  private asks = 0
  /** 现在的名单是第几个请求取来的；从本地库读出来的没有。 */
  private readonly newest = new Map<number, number>()
  /** 要取名单的群：会话 → 名单至少要包含到哪个序号。断线时留着，上线后接着取。 */
  private missing = new Map<number, number>()
  /** 名单还能用、只是旧了的，排在后面。 */
  private readonly stale = new Set<number>()
  private filling: Promise<void> | undefined
  /** 全量分帧：generated_at 相同的攒在一起，收齐才替换。 */
  private parts: { at: string; got: Map<number, P2PPeer[]> } | undefined
  private certTimer?: ReturnType<typeof setTimeout>
  private certTriedAt = 0
  private certBusy: Promise<void> | undefined
  private online = false
  private stopped = false
  private readonly opts: TrustOptions
  private readonly now: () => number

  constructor(opts: TrustOptions) {
    this.opts = opts
    this.now = opts.now ?? (() => Date.now())
  }

  /** 登录后：读回缓存，载入证书。 */
  async load(self: { user_id: number; device_id: string }): Promise<void> {
    const { store, link } = this.opts
    const [peers, crl, cert] = await Promise.all([store.listPeers(), store.getMeta(CRL_KEY), link.open(self)])
    // 读的时候可能已经收到新的推送：不能用旧的盖掉
    if (!this.peers.size) this.peers = new Map(peers.map((p) => [p.device_id, p]))
    this.crl ??= crl as Crl | undefined
    this.cert ??= cert
    await this.publish()
  }

  stop(): void {
    this.stopped = true
    this.setOnline(false)
  }

  isRevoked(serial: string): boolean {
    return !!this.crl?.revoked.some((r) => r.serial === serial)
  }

  /** 有没有能用的证书：过期 3 天内也算（同直连握手的宽限）。 */
  get ready(): boolean {
    return !!this.cert && !this.isRevoked(this.cert.serial) && this.now() <= Date.parse(this.cert.not_after) + 3 * 86_400_000
  }

  private async publish(): Promise<void> {
    await this.opts.link.trust(
      [...this.peers.values()].map(({ user_id, device_id }) => ({ user_id, device_id })),
      this.crl?.revoked.map((r) => r.serial) ?? [],
    )
    this.opts.onChange?.()
  }

  // ---- 推送 ----

  async onPush(frame: Frame): Promise<void> {
    if (frame.t === FrameP2PPeers) return this.onPeers(frame.d as P2PPeersPush)
    const d = frame.d as { kind?: string } | undefined
    if (frame.t !== 'event.push' || !d) return
    if (d.kind === EventCACRL) await this.onCrl(d as CACRLEvent)
    if (d.kind === EventCARenew) await this.renew((d as CARenewEvent).reason === CARenewCARotated)
  }

  private async onCrl({ crl_number, revoked }: CACRLEvent): Promise<void> {
    if (this.crl && crl_number < this.crl.crl_number) return
    this.crl = { crl_number, revoked: revoked.map(({ serial }) => ({ serial })) }
    await this.publish()
    await this.opts.store.putMeta(CRL_KEY, this.crl)
  }

  private async onPeers(d: P2PPeersPush): Promise<void> {
    if (d.full) {
      const count = d.parts ?? 1
      if (this.parts?.at !== d.generated_at) this.parts = { at: d.generated_at, got: new Map() }
      this.parts.got.set(d.part ?? 1, d.peers)
      if (this.parts.got.size < count) return
      const all = [...this.parts.got.values()].flat()
      this.parts = undefined
      this.peers = new Map(all.map((p) => [p.device_id, p]))
      await this.publish()
      await this.opts.store.replacePeers(all)
      return
    }
    for (const p of d.peers) this.peers.set(p.device_id, p)
    for (const r of d.removed ?? []) this.peers.delete(r.device_id)
    await this.publish()
    await this.opts.store.updatePeers(d.peers, d.removed ?? [])
  }

  // ---- 设备证书 ----

  /** 连上或断开服务端时调用；连上后检查证书要不要续期。 */
  setOnline(online: boolean): void {
    this.online = online
    // 断线前没收齐的全量作废，保留旧表；上线时不清：本地数据读得慢，这时可能已经收到前几帧
    if (!online) this.parts = undefined
    if (this.certTimer) clearTimeout(this.certTimer)
    this.certTimer = undefined
    if (online) this.checkCert()
  }

  private checkCert(): void {
    if (!this.online || this.stopped) return
    if (this.certTimer) clearTimeout(this.certTimer)
    const due = this.cert && !this.isRevoked(this.cert.serial) ? Date.parse(this.cert.renew_after) : 0
    const wait = Math.max(due, this.certTriedAt && this.certTriedAt + CERT_GAP_MS) - this.now()
    if (wait <= 0) {
      void this.renew(false)
      return
    }
    this.certTimer = setTimeout(() => this.checkCert(), Math.min(wait, CHECK_MS))
  }

  /** 申请或续期证书；刚申请过就先不申请（到时间 checkCert 会再来），换了 CA 时例外。 */
  private renew(rotated: boolean): Promise<void> {
    if (this.certBusy) return this.certBusy
    if (!rotated && this.now() - this.certTriedAt < CERT_GAP_MS) return Promise.resolve()
    this.certTriedAt = this.now()
    this.certBusy = (async () => {
      const { link, rest } = this.opts
      try {
        const csr = await link.csr()
        const [ca, res] = await Promise.all([
          rest.get<CACertsResponse>('/ca/certs'),
          rest.post<CADeviceCertResponse>('/ca/device-cert', { csr }),
        ])
        if (this.stopped) return
        this.cert = await link.install({ cert: res.cert, chain: res.chain, renew_after: res.renew_after, root_pem: ca.root_pem, device_ca_pem: ca.device_ca_pem })
        this.opts.onChange?.()
      } catch (e) {
        // 续期失败不影响在线使用：过一会再试
        console.warn('申请直连证书失败', e)
      }
    })().finally(() => {
      this.certBusy = undefined
      this.checkCert()
    })
    return this.certBusy
  }

  // ---- 群成员名单 ----

  /** 群成员名单：内存里没有就读本地库。 */
  async membersOf(convId: number): Promise<CachedMembers | undefined> {
    let list = this.members.get(convId)
    if (!list) {
      const saved = (await this.opts.store.getMeta(membersKey(convId))) as CachedMembers | undefined
      list = this.members.get(convId) ?? saved // 读的时候可能已经取到新的：不能用旧的盖掉
      if (list) this.members.set(convId, list)
    }
    return list
  }

  /** 发请求之前调用，回来时交给 putMembers；maxSeq 是这时会话的 max_seq。 */
  askMembers(maxSeq = 0): MembersAsk {
    return { no: ++this.asks, at: this.now(), seq: maxSeq }
  }

  /** 取到成员（打开群时也会取）就记下来；已经有更晚发出的请求取来的，不盖掉。 */
  async putMembers(convId: number, res: ConvMembersResponse, ask = this.askMembers()): Promise<void> {
    if ((this.newest.get(convId) ?? 0) > ask.no) return
    this.newest.set(convId, ask.no)
    const list: CachedMembers = { at: ask.at, seq: ask.seq, items: res.items.map((m) => ({ id: m.user.id, role: m.role, name: m.user.display_name })) }
    this.members.set(convId, list)
    await this.opts.store.putMeta(membersKey(convId), list)
  }

  /** 成员变了、本机刚有的群：排到最前面取，没有上线的先记着。名单已经包含到 seq 的轮到时不再请求。 */
  wantMembers(convId: number, seq: number): void {
    if (this.stopped) return
    const want = Math.max(seq, this.missing.get(convId) ?? 0)
    this.missing.delete(convId)
    this.missing = new Map([[convId, want], ...this.missing])
    void this.outdate(convId, want).catch((e: unknown) => console.error('记下名单过期失败', e))
    void this.fill()
  }

  /** missing 只在内存里：存下的那份标成过期，没取到就退出了的，下次打开、上线后照样会取。 */
  private async outdate(convId: number, want: number): Promise<void> {
    const cached = await this.membersOf(convId)
    if (this.stopped || !cached?.at || (cached.seq ?? 0) >= want) return
    if (this.members.get(convId) !== cached) return // 刚取到了新的
    const old = { ...cached, at: 0 }
    this.members.set(convId, old)
    await this.opts.store.putMeta(membersKey(convId), old)
  }

  /** 上线后检查全部群：没存过的先取，再取超过一天的、人数对不上的。 */
  async fillMembers(convs: StoredConversation[]): Promise<void> {
    for (const conv of convs) {
      if (!this.online || this.stopped) return
      if (!isActiveGroup(conv) || this.missing.has(conv.id)) continue
      const cached = await this.membersOf(conv.id)
      if (!cached) this.missing.set(conv.id, this.missing.get(conv.id) ?? 0)
      else if (!this.isFresh(conv, cached)) this.stale.add(conv.id)
    }
    await this.fill()
  }

  /** 电脑时钟往回调过的（取的时刻比现在晚）也算过期。 */
  private isFresh(conv: StoredConversation, cached: CachedMembers): boolean {
    const age = this.now() - cached.at
    return age >= 0 && age < MEMBERS_FRESH_MS && (conv.member_count === undefined || conv.member_count === cached.items.length)
  }

  /** 排着队取：一次一个，取满一组歇一会，不和别的请求抢；断线就停。 */
  private fill(): Promise<void> {
    if (!this.online || this.stopped) return Promise.resolve()
    this.filling ??= this.drain()
    return this.filling
  }

  private async drain(): Promise<void> {
    await undefined // 先让 filling 记上，再开始
    const tried = new Set<number>()
    const failed = new Map<number, number>()
    let asked = 0
    while (this.online && !this.stopped) {
      const [convId, want] = this.missing.entries().next().value ?? [this.stale.values().next().value, undefined]
      if (convId === undefined) break
      this.missing.delete(convId)
      this.stale.delete(convId)
      try {
        if (!(await this.checkMembers(convId, want ?? 0))) continue
      } catch {
        // 没有能用的名单：排到最后再试一次，还不行就等下次上线
        if (want !== undefined) (tried.has(convId) ? failed : this.missing).set(convId, Math.max(want, this.missing.get(convId) ?? 0))
        tried.add(convId)
      }
      asked += 1
      if (asked % MEMBERS_BATCH === 0 && this.missing.size + this.stale.size) await new Promise((done) => setTimeout(done, MEMBERS_REST_MS))
    }
    this.stale.clear()
    for (const [convId, want] of failed) this.missing.set(convId, Math.max(want, this.missing.get(convId) ?? 0))
    this.filling = undefined
  }

  /** 轮到一个群：排队时打开过的，名单已经是新的，不再请求。返回请求过没有。 */
  private async checkMembers(convId: number, want: number): Promise<boolean> {
    const [conv, cached] = [await this.opts.store.getConversation(convId), await this.membersOf(convId)]
    if (!conv || !isActiveGroup(conv) || (cached && (cached.seq ?? 0) >= want && this.isFresh(conv, cached))) return false
    const ask = this.askMembers(conv.max_seq)
    await this.putMembers(convId, await this.opts.convs.members(convId), ask)
    return true
  }
}
