/**
 * 直连通道在桌面端的实现（docs/design/降级状态机.md §11）：私钥、证书、TLS、广播、读写文件都在 Rust 的 p2p 插件里，这里只转发。
 *
 * - 对方发来的请求走事件 p2p://request，处理完用 p2p_reply 交回；取文件（p2p.file）也走这条，交回的本机路径只给 Rust 用，不发给对方。
 * - Rust 返回的错误是字符串：对方明确拒绝的写成“p2p:错误码”，其余是连不上、超时。
 * - 插件起不来（端口被占用、旧版本没有这些命令）时 bind 失败，界面显示不能直连。
 */
import { DirectError, type DirectCert, type DirectIdentity, type DirectLink, type DirectRequest, type DirectSighting, type LanInfo } from '@im/core'
import { installDirect } from '../im/direct'
import { Channel, invoke, listen } from './bridge'
import { pathSource, statPath } from './files'

const CODE_PREFIX = 'p2p:'

async function call<T>(cmd: string, args?: Record<string, unknown>): Promise<T> {
  try {
    return await invoke<T>(cmd, args)
  } catch (e) {
    const text = e instanceof Error ? e.message : String(e)
    throw text.startsWith(CODE_PREFIX) ? new DirectError(text.slice(CODE_PREFIX.length)) : e
  }
}

type FileHandler = Parameters<DirectLink['onFile']>[0]

export class DesktopLink implements DirectLink {
  private handler?: (req: DirectRequest) => Promise<unknown>
  private fileHandler?: FileHandler
  private sighting?: (s: DirectSighting) => void

  /** 订阅 Rust 的事件；要在 open 之前。 */
  async listen(): Promise<void> {
    await listen<DirectRequest & { id: number }>('p2p://request', ({ id, ...req }) => void this.answer(id, req))
    await listen<DirectSighting>('p2p://sighting', (s) => this.sighting?.(s))
  }

  private async answer(id: number, req: DirectRequest): Promise<void> {
    let reply: { d?: unknown; code?: string }
    try {
      reply = { d: (req.t === 'p2p.file' ? await this.answerFile(req.from, req.d) : await this.handler?.(req)) ?? {} }
    } catch (e) {
      if (!(e instanceof DirectError)) console.error('处理直连请求出错', req.t, e)
      reply = { code: e instanceof DirectError ? e.code : 'internal' }
    }
    await invoke('p2p_reply', { id, ...reply }).catch(() => undefined) // 对方可能已经断开
  }

  private answerFile(from: DirectIdentity, d: unknown): ReturnType<FileHandler> {
    const { conv_id, msg_id } = (d ?? {}) as { conv_id?: unknown; msg_id?: unknown }
    if (!this.fileHandler || typeof conv_id !== 'number' || typeof msg_id !== 'string') throw new DirectError('bad_request')
    return this.fileHandler(from, conv_id, msg_id)
  }

  bind: DirectLink['bind'] = async () => (await call<LanInfo | null>('p2p_bind')) ?? undefined
  open: DirectLink['open'] = async (self) => (await call<DirectCert | null>('p2p_open', { me: self })) ?? undefined
  close: DirectLink['close'] = (forget) => call('p2p_close', { forget })
  csr: DirectLink['csr'] = () => call('p2p_csr')
  install: DirectLink['install'] = (cert) => call('p2p_install', { cert })
  trust: DirectLink['trust'] = (peers, revoked) => call('p2p_trust', { peers, revoked })
  sign: DirectLink['sign'] = (raw) => call('p2p_sign', { raw })
  request: DirectLink['request'] = (to, t, d) => call('p2p_request', { to, t, d })
  probe: DirectLink['probe'] = (targets) => call('p2p_probe', { targets })
  discover: DirectLink['discover'] = (on) => call('p2p_discover', { on })

  fetchFile: DirectLink['fetchFile'] = async (from, file, onProgress) => {
    const progress = new Channel<number>(onProgress)
    try {
      return await call<string>('p2p_fetch', { from, file, onProgress: progress })
    } finally {
      progress.close()
    }
  }

  discardPart: DirectLink['discardPart'] = (path, msgId) => call('p2p_discard', { path, msgId })

  onRequest: DirectLink['onRequest'] = (handler) => {
    this.handler = handler
  }
  onFile: DirectLink['onFile'] = (handler) => {
    this.fileHandler = handler
  }
  onSighting: DirectLink['onSighting'] = (cb) => {
    this.sighting = cb
  }
}

/** 把名字和内容拼成一段字节：命令参数是原始字节时带不了别的参数。开头 1 字节是名字的长度。 */
function named(name: string, data: ArrayBuffer): Uint8Array {
  const head = new TextEncoder().encode(name)
  const out = new Uint8Array(1 + head.length + data.byteLength)
  out[0] = head.length
  out.set(head, 1)
  out.set(new Uint8Array(data), 1 + head.length)
  return out
}

export async function installP2P(): Promise<void> {
  const link = new DesktopLink()
  await link.listen()
  await installDirect({
    link,
    inboxPath: (name) => invoke<string>('p2p_inbox_path', { name }),
    stash: async (name, data) => invoke<string>('p2p_inbox_put', named(name, await data.arrayBuffer())),
    prune: (before) => invoke('p2p_inbox_prune', { before }),
    inbox: { room: () => invoke('p2p_inbox_room'), remove: (path) => invoke('p2p_inbox_remove', { path }) },
    source: async (path) => {
      const stat = await statPath(path).catch(() => undefined)
      return stat && !stat.dir ? pathSource(path, stat) : undefined
    },
  })
}
