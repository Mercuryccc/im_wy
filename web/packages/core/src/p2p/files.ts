/**
 * 直连传文件（docs/design/降级状态机.md §7）：图片自动取，文件由用户点“接收”；对方不在线时停住，上线后接着取。
 * 读写文件、分块、校验都在通道里（DirectLink.fetchFile），这里只管谁能取、取哪个、什么时候重试。
 */
import type { StoredMessage } from '../store-adapter'
import type { SyncEngine } from '../sync'
import { DirectError, type DirectIdentity, type DirectLink, type DirectTarget } from './link'
import { decodeRaw, type DirectMember } from './message'

const MAX_ACTIVE = 3

/** waiting 等对方上线或排队；running 正在收；failed 收不了，error 是给用户看的原因。收完后看消息的 p2p.path。 */
export interface DirectReceiving {
  state: 'waiting' | 'running' | 'failed'
  received: number
  size: number
  error?: string
}

interface Job extends DirectReceiving {
  msg: StoredMessage
  device: string
  path: string
  sha256: string
  /** 等着重试：发现对方上线、或每 30 秒清掉一次。 */
  paused: boolean
}

export interface DirectFilesOptions {
  link: DirectLink
  sync: SyncEngine
  target: (deviceId: string) => DirectTarget | undefined
  members: (convId: number) => Promise<DirectMember[] | undefined>
  imagePath?: (msg: StoredMessage) => Promise<string | undefined>
  onChange: () => void
}

interface FileContent {
  file?: { name: string; size: number; sha256?: string }
}

function errorText(code: string): string {
  if (code === 'file_gone') return '对方已移动或改动这个文件'
  if (code === 'hash_mismatch') return '文件内容校验不一致，请让对方重新发送'
  if (code === 'write_failed') return '写入本机失败，请检查磁盘空间和保存位置'
  return '对方没有提供这个文件'
}

export class DirectFiles {
  private readonly jobs = new Map<string, Job>()

  constructor(private readonly opts: DirectFilesOptions) {
    opts.link.onFile((from, convId, msgId) => this.serve(from, convId, msgId))
  }

  /** 正在收、或没收成的文件；收完或没开始收为 undefined。 */
  receiving(msgId: string): DirectReceiving | undefined {
    return this.jobs.get(msgId)
  }

  /** 收到一条直连消息：图片自动取。 */
  async received(msg: StoredMessage): Promise<void> {
    if (msg.kind !== 'image') return
    const path = await this.opts.imagePath?.(msg)
    if (path) await this.fetch(msg, path)
  }

  /** 收一条消息的文件；上次收了一半的接着存到原来的位置。返回 false 表示这条消息不能直连取文件。 */
  async fetch(msg: StoredMessage, path: string): Promise<boolean> {
    const device = msg.p2p?.raw && decodeRaw(msg.p2p.raw)?.device_id
    const file = (msg.content as FileContent).file
    if (!device || !file?.sha256) return false
    const old = this.jobs.get(msg.id)
    if (old && old.state !== 'failed') return true
    const to = msg.p2p?.saving ?? path
    this.jobs.set(msg.id, { msg, device, path: to, sha256: file.sha256, size: file.size, received: 0, state: 'waiting', paused: false })
    await this.opts.sync.patchMessage(msg.conv_id, msg.id, (m) => (m.p2p ? { ...m, p2p: { ...m.p2p, saving: to } } : undefined))
    this.pump()
    return true
  }

  /** 发现对方上线（或每 30 秒一次）：停住的接着收。 */
  retry(device?: string): void {
    for (const job of this.jobs.values()) if (!device || job.device === device) job.paused = false
    this.pump()
  }

  /** 退出降级：还在等的不再等，恢复后从服务器下载；正在收的收完为止。 */
  leave(): void {
    for (const [id, job] of this.jobs) if (job.state !== 'running') this.jobs.delete(id)
  }

  private pump(): void {
    let active = [...this.jobs.values()].filter((j) => j.state === 'running').length
    for (const job of this.jobs.values()) {
      if (active >= MAX_ACTIVE) break
      if (job.state !== 'waiting' || job.paused) continue
      active += 1
      job.state = 'running'
      void this.run(job).finally(() => this.pump())
    }
    this.opts.onChange()
  }

  private async run(job: Job): Promise<void> {
    const { link, sync, target, onChange } = this.opts
    const { conv_id, id } = job.msg
    try {
      const to = target(job.device)
      if (!to) throw new Error('不在地址表里')
      await link.fetchFile(to, { conv_id, msg_id: id, size: job.size, sha256: job.sha256, path: job.path }, (n) => {
        job.received = n
        onChange()
      })
      this.jobs.delete(id)
      await sync.patchMessage(conv_id, id, (m) => (m.p2p ? { ...m, p2p: { ...m.p2p, path: job.path, saving: undefined } } : undefined))
    } catch (e) {
      if (e instanceof DirectError) {
        job.state = 'failed'
        job.error = errorText(e.code)
        // 换个位置再收
        if (e.code === 'write_failed') {
          job.msg = { ...job.msg, p2p: { ...job.msg.p2p!, saving: undefined } }
          await sync.patchMessage(conv_id, id, (m) => (m.p2p ? { ...m, p2p: { ...m.p2p, saving: undefined } } : undefined))
        }
      } else {
        job.state = 'waiting'
        job.paused = true
      }
    }
  }

  /** 别的终端来取：只给自己发的、本机还有的文件，而且对方得是这个会话里的人。 */
  private async serve(from: DirectIdentity, convId: number, msgId: string): Promise<{ path: string; size: number; sha256: string }> {
    const { sync, members } = this.opts
    const msg = await sync.store.getMessage(convId, msgId)
    const file = (msg?.content as FileContent | undefined)?.file
    const { path } = msg?.p2p ?? {}
    if (!msg || msg.sender_id !== sync.myId || !path || !file?.sha256) throw new DirectError('not_found')
    if (from.user_id !== sync.myId) {
      const conv = await sync.getConversation(convId)
      const allowed = conv?.type === 'group' ? (await members(convId))?.some((m) => m.id === from.user_id) : conv?.type === 'direct' && conv.peer_user?.id === from.user_id
      if (!allowed) throw new DirectError('not_found')
    }
    return { path, size: file.size, sha256: file.sha256 }
  }
}
