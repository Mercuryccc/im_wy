/** 测试用的直连通道：同一个 FakeNet 里的终端在内存里互相连接，可以断网、换证书、伪造签名。 */
import type { P2PPeer, P2PPeerRef } from '@im/protocol'
import type { LanInfo } from '../client'
import { DirectError, type DirectCert, type DirectLink, type DirectRequest, type DirectSighting, type DirectTarget } from './link'

export class FakeNet {
  readonly links = new Map<string, FakeLink>()

  /** 地址表里的一项。 */
  peer(userId: number, deviceId: string): P2PPeer {
    return {
      user_id: userId, device_id: deviceId, platform: 'windows', lan_addrs: [`10.0.0.${userId}`], p2p_port: 47100,
      cert_serial: `s-${deviceId}`, cert_not_after: '2099-01-01T00:00:00Z', last_seen_at: '2027-01-11T00:00:00Z',
    }
  }
}

export class FakeLink implements DirectLink {
  up = true
  cert: DirectCert | undefined
  discovering = false
  /** 发出过的请求，按顺序。 */
  sent: Array<{ to: string; t: string; d: unknown }> = []
  csrs = 0
  /** 响应前等一等（测试同时进行的数量）。 */
  gate: (() => Promise<void>) | undefined
  peers: P2PPeerRef[] = []
  revoked: string[] = []
  private handler?: (req: DirectRequest) => Promise<unknown>
  private readonly sightings: Array<(s: DirectSighting) => void> = []

  constructor(
    readonly net: FakeNet,
    readonly self: P2PPeerRef,
    issued = true,
  ) {
    net.links.set(self.device_id, this)
    if (issued) this.cert = { ...self, serial: `s-${self.device_id}`, not_after: '2099-01-01T00:00:00Z', renew_after: '2098-12-25T00:00:00Z' }
  }

  bind = async (): Promise<LanInfo> => ({ lan_addrs: [`10.0.0.${this.self.user_id}`], p2p_port: 47100 })
  open = async () => this.cert
  close = async (forget: boolean) => {
    this.up = false
    if (forget) this.cert = undefined
  }
  csr = async () => {
    this.csrs += 1
    return `csr-${this.csrs}`
  }
  install = async (c: { cert: string; renew_after: string }) => (this.cert = { ...this.self, serial: c.cert, not_after: '2099-01-01T00:00:00Z', renew_after: c.renew_after })
  trust = async (peers: P2PPeerRef[], revoked: string[]) => {
    this.peers = peers
    this.revoked = revoked
  }
  sign = async (raw: string) => `${this.self.device_id}|${raw.slice(0, 40)}`
  discover = async (on: boolean) => void (this.discovering = on)
  onRequest = (h: (req: DirectRequest) => Promise<unknown>) => void (this.handler = h)
  onSighting = (cb: (s: DirectSighting) => void) => void this.sightings.push(cb)
  probe = async (targets: DirectTarget[]) => targets.filter((t) => this.up && this.net.links.get(t.device_id)?.up).map((t) => t.device_id)

  /** 对方收到这台终端的广播。 */
  hello(to: FakeLink): void {
    for (const cb of to.sightings) cb({ ...this.self, addr: `10.0.0.${this.self.user_id}:47100` })
  }

  async request(to: DirectTarget, t: string, d: unknown): Promise<unknown> {
    this.sent.push({ to: to.device_id, t, d })
    await this.gate?.()
    const peer = this.net.links.get(to.device_id)
    const trusts = (a: FakeLink, b: FakeLink) => !!b.cert && !a.revoked.includes(b.cert.serial) && a.peers.some((p) => p.device_id === b.self.device_id && p.user_id === b.self.user_id)
    if (!this.up || !peer?.up || !peer.handler || !trusts(this, peer) || !trusts(peer, this)) throw new Error('连不上')
    const { raw, sig } = d as { raw?: string; sig?: string }
    const verified = sig === `${this.self.device_id}|${raw?.slice(0, 40)}`
    // 经过一次 JSON，和真的一样不共用对象
    const res = await peer.handler({ from: { ...this.self, serial: this.cert!.serial }, t, d: JSON.parse(JSON.stringify(d)), verified })
    if (res === undefined) throw new DirectError('unknown_type')
    return JSON.parse(JSON.stringify(res))
  }
}
