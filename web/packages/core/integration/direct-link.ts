/**
 * 联调用的直连通道：密钥、证书请求、签名和证书检查都是真的（证书由真实的服务端签发，地址取自它推来的地址表），
 * 只有两台终端之间的传送换成进程内直接调用。TLS、广播和传文件在桌面端的 Rust 用例里测，这里没有。
 */
import { generateKeyPairSync, sign, verify, X509Certificate } from 'node:crypto'
import type { P2PPeerRef } from '@im/protocol'
import { DirectError, type DirectCert, type DirectIdentity, type DirectLink, type DirectRequest, type DirectTarget, type InstallCert, type LanInfo } from '../src/index'

const PORT = 47100
/** 开着的终端，按“IP:端口”。 */
const listening = new Map<string, CertLink>()

function der(tag: number, ...parts: Uint8Array[]): Buffer {
  const body = Buffer.concat(parts)
  const n = body.length
  return Buffer.concat([Buffer.from(n < 128 ? [tag, n] : n < 256 ? [tag, 0x81, n] : [tag, 0x82, n >> 8, n & 255]), body])
}

/** 证书里写的身份。 */
function identity(cert: X509Certificate): DirectIdentity {
  const [, user, device] = /^URI:urn:im:user:(\d+), URI:urn:im:device:([\w-]+)$/.exec(cert.subjectAltName ?? '')!
  return { user_id: Number(user), device_id: device!, serial: cert.serialNumber.toLowerCase().padStart(32, '0') }
}

export class CertLink implements DirectLink {
  private readonly keys = generateKeyPairSync('ec', { namedCurve: 'prime256v1' })
  private readonly addr: string
  private cert?: X509Certificate
  /** 设备 CA 证书。 */
  private issuer?: X509Certificate
  private peers: P2PPeerRef[] = []
  private revoked: string[] = []
  private handler?: (req: DirectRequest) => Promise<unknown>

  constructor(private readonly ip: string) {
    this.addr = `${ip}:${PORT}`
  }

  bind = async (): Promise<LanInfo> => {
    listening.set(this.addr, this)
    return { lan_addrs: [this.ip], p2p_port: PORT }
  }
  open = async (): Promise<undefined> => undefined
  close = async (): Promise<void> => void listening.delete(this.addr)

  csr = async (): Promise<string> => {
    const spki = this.keys.publicKey.export({ type: 'spki', format: 'der' })
    const info = der(0x30, der(0x02, Buffer.from([0])), der(0x30), spki, der(0xa0))
    const ecdsaSha256 = der(0x30, der(0x06, Buffer.from('2a8648ce3d040302', 'hex')))
    const csr = der(0x30, info, ecdsaSha256, der(0x03, Buffer.from([0]), sign('sha256', info, this.keys.privateKey)))
    return `-----BEGIN CERTIFICATE REQUEST-----\n${csr.toString('base64').replace(/.{1,64}/g, '$&\n')}-----END CERTIFICATE REQUEST-----\n`
  }

  install = async (c: InstallCert): Promise<DirectCert> => {
    const cert = new X509Certificate(c.cert)
    const issuer = new X509Certificate(c.device_ca_pem)
    if (!issuer.verify(new X509Certificate(c.root_pem).publicKey) || !cert.verify(issuer.publicKey)) throw new Error('证书链对不上')
    Object.assign(this, { cert, issuer })
    const iso = (s: string): string => new Date(s).toISOString()
    return { ...identity(cert), not_before: iso(cert.validFrom), not_after: iso(cert.validTo), renew_after: c.renew_after }
  }

  trust = async (peers: P2PPeerRef[], revoked: string[]): Promise<void> => void Object.assign(this, { peers, revoked })
  sign = async (raw: string): Promise<string> => sign('sha256', Buffer.from(raw, 'base64'), this.keys.privateKey).toString('base64')

  /** 对方的证书是同一个 CA 签的、没有吊销，人和终端也在地址表里，才算连得上。 */
  private accepts(cert: X509Certificate | undefined): cert is X509Certificate {
    if (!cert || !this.issuer || !cert.verify(this.issuer.publicKey)) return false
    const who = identity(cert)
    return !this.revoked.includes(who.serial) && this.peers.some((p) => p.user_id === who.user_id && p.device_id === who.device_id)
  }

  private connect(to: DirectTarget): CertLink | undefined {
    const peer = to.addrs.map((a) => listening.get(a)).find((x) => x)
    return this.accepts(peer?.cert) && identity(peer!.cert!).device_id === to.device_id && peer!.accepts(this.cert) ? peer : undefined
  }

  request = async (to: DirectTarget, t: string, d: unknown): Promise<unknown> => {
    const peer = this.connect(to)
    if (!peer?.handler) throw new Error('连不上')
    const { raw = '', sig = '' } = d as { raw?: string; sig?: string }
    const verified = verify('sha256', Buffer.from(raw, 'base64'), this.cert!.publicKey, Buffer.from(sig, 'base64'))
    // 经过一次 JSON，和真的一样不共用对象
    return JSON.parse(JSON.stringify(await peer.handler({ from: identity(this.cert!), t, d: JSON.parse(JSON.stringify(d)), verified })))
  }

  probe = async (targets: DirectTarget[]): Promise<string[]> => targets.filter((t) => this.connect(t)).map((t) => t.device_id)
  onRequest = (h: (req: DirectRequest) => Promise<unknown>): void => void (this.handler = h)
  discover = async (): Promise<void> => undefined
  onSighting = (): void => undefined
  onFile = (): void => undefined
  discardPart = async (): Promise<void> => undefined
  fetchFile = async (): Promise<string> => {
    throw new DirectError('file_gone')
  }
}
