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
/** 两次申请证书至少隔这么久，失败重试也一样（一小时最多 6 次，服务端的上限是 10 次）。 */
const CERT_GAP_MS = 10 * 60_000
/** 一次 setTimeout 最多等一小时，睡眠唤醒后也能及时发现到期。 */
const CHECK_MS = 3600_000

interface Crl {
  crl_number: number
  revoked: Array<{ serial: string }>
}

export interface CachedMembers {
  at: number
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

export class Trust {
  /** 地址表：device_id → 终端。 */
  peers = new Map<string, P2PPeer>()
  cert: DirectCert | undefined
  private crl: Crl | undefined
  private readonly members = new Map<number, CachedMembers>()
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
      list = (await this.opts.store.getMeta(membersKey(convId))) as CachedMembers | undefined
      if (list) this.members.set(convId, list)
    }
    return list
  }

  /** 取到最新的成员（打开群时也会取）就记下来。 */
  async putMembers(convId: number, res: ConvMembersResponse): Promise<void> {
    const list: CachedMembers = { at: this.now(), items: res.items.map((m) => ({ id: m.user.id, role: m.role, name: m.user.display_name })) }
    this.members.set(convId, list)
    await this.opts.store.putMeta(membersKey(convId), list)
  }

  /** 逐个群检查名单，过期或人数对不上就重新取；一次一个，不和别的请求抢。 */
  async refreshMembers(convs: StoredConversation[], force = false): Promise<void> {
    for (const conv of convs) {
      if (!this.online || this.stopped) return
      if (conv.type !== 'group' || (conv.status !== undefined && conv.status !== 'active')) continue
      const cached = await this.membersOf(conv.id)
      const fresh = cached && this.now() - cached.at < MEMBERS_FRESH_MS && (conv.member_count === undefined || conv.member_count === cached.items.length)
      if (fresh && !force) continue
      try {
        await this.putMembers(conv.id, await this.opts.convs.members(conv.id))
      } catch {
        /* 取不到就沿用旧名单，下次上线再取 */
      }
    }
  }
}
