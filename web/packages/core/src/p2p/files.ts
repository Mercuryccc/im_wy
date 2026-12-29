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

/** 同时最多收几个；都被自动取的占着时，用户点的可以再多一个。 */
const MAX_ACTIVE = 3
/** 一台终端最多同时占几个：别人也在等时一个；没有别人时两个，总留一个给后来的。 */
const MAX_PER_DEVICE = 2
/** 没连上的隔多久再取，按每 30 秒一次的 retry 数：1、2、4……最多 20 次（10 分钟）。 */
const MAX_REST = 20

/** 编号是发送的终端自己起的，不同会话里可能一样：按“会话 + 编号”记。 */
const keyOf = (convId: number, msgId: string): string => `${convId}:${msgId}`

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
  /** 没连上过几次。 */
  tries: number
  /** 再过几次 retry 才接着取；发现对方上线时马上清掉。 */
  rest: number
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
  /** 终端 → 连着几次没给：排在别的终端后面。给了就清掉。 */
  private readonly misses = new Map<string, number>()
  /** 自动取的一个个判断，前一个算进去了再看后一个。 */
  private autoTurn: Promise<unknown> = Promise.resolve()

  constructor(private readonly opts: DirectFilesOptions) {
    opts.link.onFile((from, convId, msgId) => this.serve(from, convId, msgId))
  }

  /** 正在收、或没收成的文件；收完或没开始收为 undefined。 */
  receiving(convId: number, msgId: string): DirectReceiving | undefined {
    return this.jobs.get(keyOf(convId, msgId))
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
    const key = keyOf(msg.conv_id, msg.id)
    if (!this.autos.allows(key, from, size, now())) return
    if (inbox) {
      const { used, free } = await inbox.room()
      let coming = size
      for (const [k, j] of this.jobs) if (j.auto && j.state !== 'failed' && k !== key) coming += j.size - j.received
      if (used + coming > INBOX_MAX || free - coming < DISK_KEEP) return
    }
    // 排队的时候服务端已经说了不给存档
    if ((await sync.store.getMessage(msg.conv_id, msg.id))?.p2p?.state === 'rejected') return
    if (await this.fetchImage(msg, true)) this.autos.add(key, from, size, now())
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
    const key = keyOf(msg.conv_id, msg.id)
    const old = this.jobs.get(key)
    if (old && old.state !== 'failed') {
      // 还在等的，用户点了就按用户点的排，马上再试；次数也清掉，不然每点一次下回自动再试就隔得更久
      if (!auto) {
        old.auto = false
        if (old.state === 'waiting') old.rest = old.tries = 0
        this.pump()
      }
      return true
    }
    // 别的文件正往这个位置存、或存了一半：换个名字，不能写进同一个文件
    const pending = await this.opts.sync.store.listPending()
    const taken = new Set([...this.jobs].filter(([k]) => k !== key).map(([, j]) => j.path.toLowerCase()))
    for (const m of pending) if (keyOf(m.conv_id, m.id) !== key && m.p2p?.saving) taken.add(m.p2p.saving.toLowerCase())
    if (this.jobs.get(key) !== old) return true // 等的时候又点了一次
    const to = msg.p2p?.saving ?? freePath(path, taken)
    const stale = msg.p2p?.stale
    if (stale && stale.toLowerCase() !== to.toLowerCase()) this.discard(stale, msg.id)
    this.jobs.set(key, { msg, device, path: to, sha256: file.sha256, size: file.size, received: 0, state: 'waiting', tries: 0, rest: 0, auto })
    await this.opts.sync.patchMessage(msg.conv_id, msg.id, (m) => (m.p2p ? { ...m, p2p: { ...m.p2p, saving: to, stale: undefined } } : undefined))
    this.pump()
    return true
  }

  /** 发现对方上线，或每 30 秒一次：停住的接着收。没连上的次数不清，不然不停地上线又排到前面。 */
  retry(device?: string): void {
    for (const job of this.jobs.values()) {
      if (!device) job.rest = Math.max(0, job.rest - 1)
      else if (job.device === device) job.rest = 0
    }
    this.pump()
  }

  /** 退出降级：还在等的不再等，恢复后从服务器下载；正在收的收完为止。 */
  leave(): void {
    this.misses.clear()
    for (const [id, job] of this.jobs) if (job.state !== 'running') this.jobs.delete(id)
  }

  /** 消息已经存档，文件从服务器下载：没收完的部分用不上了。正在收的收完为止。 */
  archived(msg: StoredMessage): void {
    const key = keyOf(msg.conv_id, msg.id)
    const job = this.jobs.get(key)
    if (job?.state === 'running') {
      job.archived = true
      return
    }
    this.jobs.delete(key)
    for (const path of [msg.p2p?.saving, msg.p2p?.stale]) if (path) this.discard(path, msg.id)
  }

  /** 消息换了编号（原来的被别人占用）：正在收的收完记到新的上，还在等的不再收。 */
  moved(from: string, msg: StoredMessage): void {
    this.rekey(from, msg, msg.p2p)
    void this.rejected(msg.conv_id, msg.id)
  }

  /** 发送者换了编号的那条已经存档，本机原来那条并了过去：和存档一样，没收完的用不上了；正在收的收完记到新的上。 */
  merged(old: StoredMessage, msg: StoredMessage): void {
    const job = this.rekey(old.id, msg, old.p2p)
    if (job) job.archived = true
  }

  /** 没收完的部分在磁盘上带着原来的编号：按原来的删。正在收的只换到新的编号上，返回它。 */
  private rekey(from: string, msg: StoredMessage, p2p: StoredMessage['p2p']): Job | undefined {
    const old = keyOf(msg.conv_id, from)
    const job = this.jobs.get(old)
    this.jobs.delete(old)
    const running = job?.state === 'running' ? job : undefined
    if (running) this.jobs.set(keyOf(msg.conv_id, msg.id), Object.assign(running, { msg }))
    for (const part of [running ? undefined : p2p?.saving, p2p?.stale]) if (part) this.discard(part, from)
    return running
  }

  /** 服务端不给存档：自动收下的图片删掉，没收完的不再收；只是编号被占用的，收下的留着。用户自己选位置保存的不动；正在收的收完再处理。 */
  async rejected(convId: number, msgId: string): Promise<void> {
    const { sync, inbox, onChange } = this.opts
    const key = keyOf(convId, msgId)
    const job = this.jobs.get(key)
    if (job?.state === 'running') {
      job.archived = true
      return
    }
    this.jobs.delete(key)
    const p2p = (await sync.store.getMessage(convId, msgId))?.p2p
    if (!p2p?.received_at || p2p.state !== 'rejected') return // 自己发的
    for (const part of [p2p.saving, p2p.stale]) if (part) this.discard(part, msgId)
    let gone = !!p2p.path && p2p.reason !== OfflineRejectIDConflict
    if (gone && !(await this.shared(convId, [msgId, p2p.was], p2p.path!))) gone = !!(await inbox?.remove(p2p.path!).catch((e: unknown) => console.error('删除收下的图片失败', e)))
    await sync.patchMessage(convId, msgId, (m) => (m.p2p ? { ...m, p2p: { ...m.p2p, saving: undefined, stale: undefined, ...(gone ? { path: undefined } : {}) } } : undefined))
    onChange()
  }

  /** 以前存下的文件名里没有会话：别的会话里相同编号的消息可能指着同一个文件，那就不能删，只去掉这一条的。 */
  private async shared(convId: number, ids: Array<string | undefined>, path: string): Promise<boolean> {
    const { store } = this.opts.sync
    for (const conv of await store.listConversations()) {
      if (conv.id === convId) continue
      for (const id of ids) if (id && (await store.getMessage(conv.id, id))?.p2p?.path?.toLowerCase() === path.toLowerCase()) return true
    }
    return false
  }

  private discard(path: string, msgId: string): void {
    void this.opts.link.discardPart(path, msgId).catch((e: unknown) => console.error('删除没收完的文件失败', e))
  }

  private pump(): void {
    for (let job = this.next(); job; job = this.next()) {
      job.state = 'running'
      void this.run(job).finally(() => this.pump())
    }
    this.opts.onChange()
  }

  /** 接下来收哪个：先是现在没在收的终端的，再是用户点的，再是一直给得出来的终端，再是失败少的，最后按先后。 */
  private next(): Job | undefined {
    const jobs = [...this.jobs.values()]
    const running = jobs.filter((j) => j.state === 'running')
    if (running.length > MAX_ACTIVE) return undefined
    const extra = running.every((r) => r.auto)
    const busy = (j: Job) => running.filter((r) => r.device === j.device).length
    const rank = (j: Job) => [busy(j), j.auto ? 1 : 0, this.misses.get(j.device) ?? 0, j.tries]
    const ready = jobs.filter((j) => j.state === 'waiting' && !j.rest && busy(j) < MAX_PER_DEVICE && (running.length < MAX_ACTIVE || (extra && !j.auto))).map((job) => ({ job, rank: rank(job) }))
    ready.sort((a, b) => a.rank.map((n, i) => n - b.rank[i]!).find((n) => n) ?? 0)
    return ready[0]?.job
  }

  private async run(job: Job): Promise<void> {
    const { link, sync, target, onChange } = this.opts
    const { conv_id, id } = job.msg
    /** 这一次从哪里接着取（第一次报的是已经有的部分），有没有收到新的内容。 */
    let first = -1
    let moved = false
    try {
      const to = target(job.device)
      if (!to) throw new Error('不在地址表里')
      const path = await link.fetchFile(to, { conv_id, msg_id: id, size: job.size, sha256: job.sha256, path: job.path }, (n) => {
        if (first < 0) first = n
        else if (n > first) moved = true
        job.received = n
        onChange()
      })
      this.misses.delete(job.device)
      const now = job.msg.id // 收的时候可能换了编号
      this.jobs.delete(keyOf(conv_id, now))
      let refused = false
      await sync.patchMessage(conv_id, now, (m) => {
        refused = m.p2p?.state === 'rejected'
        return m.p2p ? { ...m, p2p: { ...m.p2p, path, saving: undefined } } : undefined
      })
      if (refused) await this.rejected(conv_id, now)
    } catch (e) {
      if (job.archived) {
        this.jobs.delete(keyOf(conv_id, job.msg.id))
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
        if (moved) job.tries = 0 // 收到过新内容的不加倍等
        job.rest = Math.min(2 ** job.tries++, MAX_REST)
        this.misses.set(job.device, (this.misses.get(job.device) ?? 0) + 1)
      }
    }
  }

  /** 别的终端来取：只给自己发的、本机还有的文件，而且对方得是这个会话里的人。 */
  private async serve(from: DirectIdentity, convId: number, msgId: string): Promise<{ path: string; size: number; sha256: string }> {
    const { sync, members } = this.opts
    // 先看是不是会话里的人：不是的不去查
    if (from.user_id !== sync.myId) {
      const conv = await sync.getConversation(convId)
      const allowed = conv?.type === 'group' ? (await members(convId))?.some((m) => m.id === from.user_id) : conv?.type === 'direct' && conv.peer_user?.id === from.user_id
      if (!allowed) throw new DirectError('not_found')
    }
    const found = await sync.store.getMessage(convId, msgId)
    // 换过编号的，对方手里还是原来的编号
    const now = found?.p2p ? undefined : await sync.renumberedTo(convId, msgId)
    const msg = now ? await sync.store.getMessage(convId, now) : found
    const file = (msg?.content as FileContent | undefined)?.file
    const { path } = msg?.p2p ?? {}
    const sha256 = msg?.p2p?.sha256 ?? file?.sha256
    if (!msg || msg.sender_id !== sync.myId || !path || !file || !sha256) throw new DirectError('not_found')
    return { path, size: file.size, sha256 }
  }
}
