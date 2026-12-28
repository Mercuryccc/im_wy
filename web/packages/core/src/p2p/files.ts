/**
 * 直连传文件（docs/design/降级状态机.md §7）：图片自动取（有上限，超过的等用户点），文件由用户点“接收”；对方不在线时停住，上线后接着取。
 * 读写文件、分块、校验都在通道里（DirectLink.fetchFile），这里只管谁能取、取哪个、什么时候重试。
 */
import { OfflineRejectIDConflict } from '@im/protocol'
import type { StoredMessage } from '../store-adapter'
import type { SyncEngine } from '../sync'
import { DirectError, type DirectIdentity, type DirectLink, type DirectTarget } from './link'
import { AutoImages, DISK_KEEP, INBOX_MAX, type InboxRoom } from './limits'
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
  /** 自动取的。 */
  auto: boolean
  /** 等着重试：发现对方上线、或每 30 秒清掉一次。 */
  paused: boolean
  /** 收的时候消息已经存档、或服务端不给存档：没收成就不再接着收。 */
  archived?: boolean
}

export interface DirectFilesOptions {
  link: DirectLink
  sync: SyncEngine
  target: (deviceId: string) => DirectTarget | undefined
  members: (convId: number) => Promise<DirectMember[] | undefined>
  imagePath?: (msg: StoredMessage) => Promise<string | undefined>
  inbox?: DirectInbox
  now: () => number
  onChange: () => void
}

/** 收件目录（自动收到的图片放在这里）；没有的话不查大小。 */
export interface DirectInbox {
  room: () => Promise<InboxRoom>
  /** 删掉收件目录里的一个文件；不在收件目录里的不动，返回 false。 */
  remove: (path: string) => Promise<boolean>
}

/** 和别的文件撞名时换一个：“周报.docx”→“周报 (2).docx”。 */
function freePath(path: string, taken: Set<string>): string {
  const [, stem = path, ext = ''] = /^(.*?[^\\/])(\.[^.\\/]*)?$/s.exec(path) ?? []
  let out = path
  for (let n = 2; taken.has(out.toLowerCase()); n++) out = `${stem} (${n})${ext}`
  return out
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
  private readonly autos = new AutoImages()
  /** 自动取的一个个判断，前一个算进去了再看后一个。 */
  private autoTurn: Promise<unknown> = Promise.resolve()

  constructor(private readonly opts: DirectFilesOptions) {
    opts.link.onFile((from, convId, msgId) => this.serve(from, convId, msgId))
  }

  /** 正在收、或没收成的文件；收完或没开始收为 undefined。 */
  receiving(msgId: string): DirectReceiving | undefined {
    return this.jobs.get(msgId)
  }

  /** 收到一条直连消息：图片自动取，超过上限的等用户点“接收”。 */
  async received(msg: StoredMessage): Promise<void> {
    if (msg.kind !== 'image') return
    const turn = this.autoTurn.then(() => this.autoFetch(msg))
    this.autoTurn = turn.catch((e: unknown) => console.error('自动收图片失败', e))
    await this.autoTurn
  }

  private async autoFetch(msg: StoredMessage): Promise<void> {
    const { sync, inbox, now } = this.opts
    const size = (msg.content as FileContent).file?.size ?? 0
    const from = msg.sender_id ?? 0
    if (!this.autos.allows(msg.id, from, size, now())) return
    if (inbox) {
      const { used, free } = await inbox.room()
      let coming = size
      for (const j of this.jobs.values()) if (j.auto && j.state !== 'failed' && j.msg.id !== msg.id) coming += j.size - j.received
      if (used + coming > INBOX_MAX || free - coming < DISK_KEEP) return
    }
    // 排队的时候服务端已经说了不给存档
    if ((await sync.store.getMessage(msg.conv_id, msg.id))?.p2p?.state === 'rejected') return
    if (await this.fetchImage(msg, true)) this.autos.add(msg.id, from, size, now())
  }

  /** 收图片，存进收件目录。返回 false 表示太大，要选位置保存。 */
  async fetchImage(msg: StoredMessage, auto = false): Promise<boolean> {
    const path = await this.opts.imagePath?.(msg)
    return !!path && this.fetch(msg, path, auto)
  }

  /** 收一条消息的文件；上次收了一半的接着存到原来的位置。返回 false 表示这条消息不能直连取文件。 */
  async fetch(msg: StoredMessage, path: string, auto = false): Promise<boolean> {
    const device = msg.p2p?.raw && decodeRaw(msg.p2p.raw)?.device_id
    const file = (msg.content as FileContent).file
    if (!device || !file?.sha256) return false
    const old = this.jobs.get(msg.id)
    if (old && old.state !== 'failed') return true
    // 别的文件正往这个位置存、或存了一半：换个名字，不能写进同一个文件
    const pending = await this.opts.sync.store.listPending()
    const taken = new Set([...this.jobs.values()].filter((j) => j.msg.id !== msg.id).map((j) => j.path.toLowerCase()))
    for (const m of pending) if (m.id !== msg.id && m.p2p?.saving) taken.add(m.p2p.saving.toLowerCase())
    if (this.jobs.get(msg.id) !== old) return true // 等的时候又点了一次
    const to = msg.p2p?.saving ?? freePath(path, taken)
    const stale = msg.p2p?.stale
    if (stale && stale.toLowerCase() !== to.toLowerCase()) this.discard(stale, msg.id)
    this.jobs.set(msg.id, { msg, device, path: to, sha256: file.sha256, size: file.size, received: 0, state: 'waiting', paused: false, auto })
    await this.opts.sync.patchMessage(msg.conv_id, msg.id, (m) => (m.p2p ? { ...m, p2p: { ...m.p2p, saving: to, stale: undefined } } : undefined))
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

  /** 消息已经存档，文件从服务器下载：没收完的部分用不上了。正在收的收完为止。 */
  archived(msg: StoredMessage): void {
    const job = this.jobs.get(msg.id)
    if (job?.state === 'running') {
      job.archived = true
      return
    }
    this.jobs.delete(msg.id)
    for (const path of [msg.p2p?.saving, msg.p2p?.stale]) if (path) this.discard(path, msg.id)
  }

  /** 消息换了编号（原来的被别人占用）：正在收的收完记到新的上，还在等的不再收。 */
  moved(from: string, msg: StoredMessage): void {
    const job = this.jobs.get(from)
    this.jobs.delete(from)
    if (job?.state === 'running') this.jobs.set(msg.id, Object.assign(job, { msg }))
    void this.rejected(msg.conv_id, msg.id)
  }

  /** 服务端不给存档：自动收下的图片删掉，没收完的不再收；只是编号被占用的，收下的留着。用户自己选位置保存的不动；正在收的收完再处理。 */
  async rejected(convId: number, msgId: string): Promise<void> {
    const { sync, inbox, onChange } = this.opts
    const job = this.jobs.get(msgId)
    if (job?.state === 'running') {
      job.archived = true
      return
    }
    this.jobs.delete(msgId)
    const p2p = (await sync.store.getMessage(convId, msgId))?.p2p
    if (!p2p?.received_at || p2p.state !== 'rejected') return // 自己发的
    for (const part of [p2p.saving, p2p.stale]) if (part) this.discard(part, msgId)
    const gone = !!p2p.path && p2p.reason !== OfflineRejectIDConflict && !!(await inbox?.remove(p2p.path).catch((e: unknown) => console.error('删除收下的图片失败', e)))
    await sync.patchMessage(convId, msgId, (m) => (m.p2p ? { ...m, p2p: { ...m.p2p, saving: undefined, stale: undefined, ...(gone ? { path: undefined } : {}) } } : undefined))
    onChange()
  }

  private discard(path: string, msgId: string): void {
    void this.opts.link.discardPart(path, msgId).catch((e: unknown) => console.error('删除没收完的文件失败', e))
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
      const path = await link.fetchFile(to, { conv_id, msg_id: id, size: job.size, sha256: job.sha256, path: job.path }, (n) => {
        job.received = n
        onChange()
      })
      const now = job.msg.id // 收的时候可能换了编号
      this.jobs.delete(now)
      let refused = false
      await sync.patchMessage(conv_id, now, (m) => {
        refused = m.p2p?.state === 'rejected'
        return m.p2p ? { ...m, p2p: { ...m.p2p, path, saving: undefined } } : undefined
      })
      if (refused) await this.rejected(conv_id, now)
    } catch (e) {
      if (job.archived) {
        this.jobs.delete(job.msg.id)
        this.discard(job.path, id)
        return
      }
      // busy、internal 是对方一时处理不了，和连不上一样过一会再取
      if (e instanceof DirectError && e.code !== 'busy' && e.code !== 'internal') {
        job.state = 'failed'
        job.error = errorText(e.code)
        // 换个位置再收
        if (e.code === 'write_failed') {
          job.msg = { ...job.msg, p2p: { ...job.msg.p2p!, saving: undefined, stale: job.path } }
          await sync.patchMessage(conv_id, id, (m) => (m.p2p ? { ...m, p2p: { ...m.p2p, saving: undefined, stale: job.path } } : undefined))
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
    const found = await sync.store.getMessage(convId, msgId)
    // 换过编号的，对方手里还是原来的编号
    const msg = found?.p2p ? found : ((await sync.store.listMessages(convId)).find((m) => m.p2p?.was === msgId) ?? found)
    const file = (msg?.content as FileContent | undefined)?.file
    const { path } = msg?.p2p ?? {}
    const sha256 = msg?.p2p?.sha256 ?? file?.sha256
    if (!msg || msg.sender_id !== sync.myId || !path || !file || !sha256) throw new DirectError('not_found')
    if (from.user_id !== sync.myId) {
      const conv = await sync.getConversation(convId)
      const allowed = conv?.type === 'group' ? (await members(convId))?.some((m) => m.id === from.user_id) : conv?.type === 'direct' && conv.peer_user?.id === from.user_id
      if (!allowed) throw new DirectError('not_found')
    }
    return { path, size: file.size, sha256 }
  }
}
