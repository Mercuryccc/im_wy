/**
 * 直连通道的接口（docs/design/降级状态机.md §11）：桌面端由 Rust 的 p2p 插件实现，测试里用内存里互相连接的假实现。
 *
 * 分工：通道管私钥、证书、TLS、广播、探测和按块读写文件，不懂会话和群；谁能发、收不收、补传什么由 p2p/ 下的规则决定。
 * raw、sig 一律是标准 Base64，原样传来传去，不重新序列化。
 */
import type { P2PPeerRef } from '@im/protocol'
import type { LanInfo } from '../client'

/** 一台要连的终端：addrs 是“IP:端口”，按先后尝试（广播看到的地址在前，地址表里的在后）。 */
export interface DirectTarget extends P2PPeerRef {
  addrs: string[]
}

/** 对方在 TLS 握手时出示的证书里的身份；已经查过证书链、有效期、吊销列表和地址表。 */
export interface DirectIdentity extends P2PPeerRef {
  serial: string
}

/** 本机保存的设备证书。 */
export interface DirectCert extends DirectIdentity {
  not_before: string
  not_after: string
  renew_after: string
}

/** 广播里看到的一台终端：只是候选地址，不能当身份用。 */
export interface DirectSighting extends P2PPeerRef {
  /** “IP:端口”。 */
  addr: string
}

/** 对方明确拒绝（code 见 §4.3 的表）；连不上、超时是普通的 Error。 */
export class DirectError extends Error {
  constructor(
    readonly code: string,
    msg = code,
  ) {
    super(msg)
    this.name = 'DirectError'
  }
}

export interface DirectRequest {
  from: DirectIdentity
  t: string
  d: unknown
  /** 仅 p2p.msg：raw、sig 是否能用对方证书的公钥验证。 */
  verified?: boolean
}

export interface InstallCert {
  cert: string
  chain: string[]
  renew_after: string
  root_pem: string
  device_ca_pem: string
}

/** 从对方取一个文件；内容不经过 WebView，由通道直接写盘。 */
export interface DirectFetch {
  conv_id: number
  msg_id: string
  size: number
  sha256: string
  /** 存到哪里；收的时候写 `<path>.<消息 ID>.part`，已有这个文件就从它的长度接着取，校验通过才改名。 */
  path: string
}

export interface DirectLink {
  /** 开始监听并返回本机地址和端口；监听不了返回 undefined。可以重复调用，返回最新的地址。 */
  bind(): Promise<LanInfo | undefined>
  /** 登录后载入这个账号的密钥和证书；没有证书、或不是这台终端的，返回 undefined。之后才接受别人的连接。 */
  open(self: P2PPeerRef): Promise<DirectCert | undefined>
  /** 退出登录：断开全部连接；forget 时删掉证书（密钥留着）。 */
  close(forget: boolean): Promise<void>
  /** 证书请求（PEM）；还没有密钥时先生成。 */
  csr(): Promise<string>
  install(cert: InstallCert): Promise<DirectCert>
  /** 握手时用的名单和吊销列表；已经建好的连接也按新的再查一遍。 */
  trust(peers: P2PPeerRef[], revoked: string[]): Promise<void>
  /** 用设备私钥签名（ECDSA P-256、SHA-256、ASN.1）。 */
  sign(raw: string): Promise<string>
  /** 发一个请求并等响应的 d；需要时先建连接。 */
  request(to: DirectTarget, t: string, d: unknown): Promise<unknown>
  /** 取文件，返回实际存到的位置（收的时候那里多出别的文件就换名）；断开时抛普通的 Error（再调一次就续传），校验两次都不一致抛 DirectError('hash_mismatch')。 */
  fetchFile(from: DirectTarget, file: DirectFetch, onProgress: (received: number) => void): Promise<string>
  /** 删掉 `<path>.<消息 ID>.part`：换了保存位置，或消息已经存档。 */
  discardPart(path: string, msgId: string): Promise<void>
  /** 对方来取文件：返回本机路径，不能给就抛 DirectError；路径不会告诉对方。 */
  onFile(handler: (from: DirectIdentity, convId: number, msgId: string) => Promise<{ path: string; size: number; sha256: string }>): void
  /** 逐个试连（同时最多 32 个），返回连得上的 device_id。 */
  probe(targets: DirectTarget[]): Promise<string[]>
  /** 开始或停止广播（第 1 分钟每 10 秒，之后每 60 秒）。 */
  discover(on: boolean): Promise<void>
  /** 对方发来的请求：返回响应的 d，抛 DirectError 就回错误码。 */
  onRequest(handler: (req: DirectRequest) => Promise<unknown>): void
  onSighting(cb: (s: DirectSighting) => void): void
}
