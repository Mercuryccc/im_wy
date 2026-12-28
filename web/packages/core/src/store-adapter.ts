/**
 * 存储适配接口（同步引擎交付项）：保存会话、消息、已读位置、联系人。
 *
 * 浏览器端用内存实现（计划禁止浏览器端把消息写进本地存储）；桌面端经 Tauri 命令读写 SQLCipher 本地库
 * （desktop-store.ts，「本地加密库、登录态与本地搜索」）。
 * 实现必须保证：同一会话内消息按 (hlc, id) 有序可取；read_seq 只增不减由引擎负责。
 */
import type { AIMessageMeta, P2PPeer, P2PPeerRef } from '@im/protocol'
import type { compareMessageOrder } from './hlc'

/** 会话对象（docs/api/http/convs.md「会话对象」的客户端缓存子集 + 本地状态）。 */
export interface StoredConversation {
  id: number
  type?: string
  name?: string
  title?: string
  peer_user?: { id: number; display_name: string }
  peer_app_id?: number
  member_count?: number
  owner_id?: number
  /** 部门群对应的部门 ID（部门群没有群主，成员由组织架构决定）。 */
  dept_id?: number
  role?: string
  status?: string
  /** 退出、被移出、群解散时那条 system 消息的序号；只能看到不大于它的消息。 */
  left_seq?: number
  max_seq: number
  joined_seq?: number
  read_seq?: number
  unread?: number
  mention_seq?: number
  /** 直连收到、还没有序号的未读（服务端不知道，不在 unread 里）；补传后有了序号、或看过就减掉。界面显示两者之和。 */
  unread_local?: number
  /** unread_local 里有 @ 本人的；unread_local 清零时一起清掉。 */
  mention_local?: boolean
  pinned?: boolean
  muted?: boolean
  hidden_seq?: number
  readonly_reason?: string
  /** 服务端给的只有摘要要用的内容，不是完整的消息：不能写进消息库、不能打开。 */
  last_msg?: unknown
  notice?: unknown
  mute_all?: boolean
}

/** 写会话时只带有变化的字段，其余保持原样。 */
export type ConversationPatch = Partial<StoredConversation> & Pick<StoredConversation, 'id'>

/** 消息对象（docs/api/messages.md「消息对象」+ 本地发送状态）。 */
export interface StoredMessage {
  conv_id: number
  seq?: number
  id: string
  sender_kind?: string
  sender_id?: number
  kind: string
  content?: unknown
  hlc: string
  created_at?: string
  origin?: string
  recalled?: { by_kind?: string; by: number; at: string }
  /** AI 的回答、转发的 AI 内容才有（ai.md「Message.ai」）。 */
  ai?: AIMessageMeta
  /** 本地发送状态：服务端确认后消失（已发送）；failed 时用户可手动重发。 */
  local?: { status: 'sending' | 'failed'; error?: string; failedAt?: number; ask?: AskOptions }
  /** 降级直连的消息（docs/design/降级状态机.md §10）；服务端给的消息没有。 */
  p2p?: P2PState
}

/** AI 对话里的提问：用哪个模型，不带时用首选；带 kb 的是问文件库，space_ids 不填为全部有权限的空间。 */
export interface AskOptions {
  model_id?: string
  kb?: { space_ids?: number[] }
}

/** 降级消息在本机的状态。 */
export interface P2PState {
  /** pending 还没补传到服务端；archived 已存档（raw、sig 随之删掉）；rejected 服务端拒绝存档。 */
  state: 'pending' | 'archived' | 'rejected'
  raw?: string
  sig?: string
  /** rejected 的原因（offline.md「补传」的 reason）。 */
  reason?: string
  /** 自己发的：已确认收到的终端，和它们属于哪个用户。 */
  acks?: Array<{ user_id: number; device_id: string }>
  /** 自己发的：拒收的终端和原因。 */
  refused?: Array<{ user_id: number; device_id: string; code: string }>
  /** 收到的：本机收到的时间（消息里的时间是发送端自己写的）。 */
  received_at?: string
  /** 收到的：还算在会话的 unread_local 里（没看过，也还没有序号）。 */
  unread?: true
  /** 文件在本机的位置：自己发的是原文件，收到的是收完后的位置。 */
  path?: string
  /** 自己发的：path 在收件目录里，是加密存放的（粘贴来的文件），用别的程序打不开。 */
  sealed?: true
  /** 自己发的文件的校验值：补传后消息内容换成服务端的，里面没有它，别人还来取时要用。 */
  sha256?: string
  /** 正在收、还没收完的文件要存到哪里：重启后点“接收”从断开的地方接着收。 */
  saving?: string
  /** 写不进去、收了一半的位置：换了位置就删掉那里没收完的部分，还存到那里就接着收。 */
  stale?: string
  /** 编号被别人的消息占用，换过一次：原来的编号。 */
  was?: string
  /** 自己发的：换了编号、或引用的那条换了编号，raw 和 sig 还是原来的，补传前要重新签名。 */
  resign?: true
}

/** 成员已读位置（read.push 的 members / REST 已读名单快照）。 */
export interface MemberRead {
  user_id: number
  read_seq: number
}

/** 联系人缓存（组织数据由 im-web-main 经 REST 同步后写入；桌面端持久化）。 */
export interface StoredContact {
  id: number
  username?: string
  display_name?: string
  dept_id?: number
  pinyin?: string
}

/** 地址表缓存的一项（offline.md「地址表」）；降级直连用，按 device_id 区分。 */
export type StoredPeer = P2PPeer

/** 设置页「本地数据」：后三项只存在本机，清理时留下。 */
export interface LocalUsage {
  /** 本地库的大小（字节）。 */
  bytes: number
  /** 还没补传的直连消息。 */
  waiting: number
  /** 发送中和发送失败的。 */
  unsent: number
  /** 服务端拒绝存档的直连消息。 */
  refused: number
}

export interface SyncStore {
  // 会话
  putConversation(conv: ConversationPatch): Promise<void>
  getConversation(id: number): Promise<StoredConversation | undefined>
  listConversations(): Promise<StoredConversation[]>
  removeConversation(id: number): Promise<void>
  // 消息
  putMessage(msg: StoredMessage): Promise<void>
  getMessage(convId: number, msgId: string): Promise<StoredMessage | undefined>
  listMessages(convId: number): Promise<StoredMessage[]>
  /** 删掉一条消息（服务端已过保留期、不再存档的降级消息）。 */
  removeMessage(convId: number, msgId: string): Promise<void>
  /** 全部还没补传的降级消息（p2p.state 为 pending），按 (hlc, id) 排序。 */
  listPending(): Promise<StoredMessage[]>
  /** 删除本地缓存里 created_at 早于 cutoffIso 的消息（保留期 event.push · retention）。 */
  pruneMessagesBefore(cutoffIso: string): Promise<void>
  /** 会话内本地最大序号；无消息时返回 undefined。 */
  getLocalMaxSeq(convId: number): Promise<number | undefined>
  setLocalMaxSeq(convId: number, seq: number): Promise<void>
  // 已读
  getReadSeq(convId: number): Promise<number | undefined>
  setReadSeq(convId: number, readSeq: number, unread?: number): Promise<void>
  putMemberReads(convId: number, reads: MemberRead[]): Promise<void>
  listMemberReads(convId: number): Promise<MemberRead[]>
  // 联系人
  putContacts(contacts: StoredContact[]): Promise<void>
  listContacts(): Promise<StoredContact[]>
  // 地址表缓存（写入时机由降级模式的交付项决定）
  /** 全量：整体替换（收齐全部分帧后再调）。 */
  replacePeers(peers: StoredPeer[]): Promise<void>
  /** 增量：新增或有变化的按 device_id 覆盖，removed 里的删掉。 */
  updatePeers(peers: StoredPeer[], removed: P2PPeerRef[]): Promise<void>
  listPeers(): Promise<StoredPeer[]>
  // 零散的缓存（吊销列表、群成员名单等降级要用的快照）：整个值覆盖，undefined 表示删掉
  getMeta(key: string): Promise<unknown>
  putMeta(key: string, value: unknown): Promise<void>
  /** 桌面端本地库占了多少、有哪些清理时会留下；浏览器端没有，库打不开、这次登录改用内存时是 undefined。 */
  usage?(): Promise<LocalUsage | undefined>
  /**
   * 清理聊天记录缓存：只删服务端还取得回来的消息，返回删了几条。删完的会话 getLocalMaxSeq 是 undefined；
   * 留下的带序号的消息中间不缺；已经离开的会话不清。要经 SyncEngine.clearSynced 调，不要直接调。
   */
  clearSynced?(): Promise<number | undefined>
  /** 清空（浏览器端退出登录时）。 */
  clear(): Promise<void>
  /** 持久化的实现（桌面端）退出登录时只关库、不清空；有这个方法时引擎 stop() 调它而不调 clear()。 */
  close?(): Promise<void>
}

/** 内存实现：浏览器端使用；排序依赖 (hlc, id)（import 自 hlc.ts 的 compareMessageOrder）。 */
export function createMemorySyncStore(order: typeof compareMessageOrder): SyncStore {
  const convs = new Map<number, StoredConversation>()
  const messages = new Map<number, StoredMessage[]>()
  const localMax = new Map<number, number>()
  const readSeqs = new Map<number, { readSeq: number; unread?: number }>()
  const memberReads = new Map<number, MemberRead[]>()
  let contacts: StoredContact[] = []
  const peers = new Map<string, StoredPeer>()
  const meta = new Map<string, unknown>()

  function sorted(convId: number): StoredMessage[] {
    let list = messages.get(convId)
    if (!list) {
      list = []
      messages.set(convId, list)
    }
    return list
  }

  return {
    async putConversation(conv) {
      const prev = convs.get(conv.id)
      convs.set(conv.id, { max_seq: 0, ...prev, ...conv })
    },
    async getConversation(id) {
      return convs.get(id)
    },
    async listConversations() {
      return [...convs.values()]
    },
    async removeConversation(id) {
      convs.delete(id)
    },
    async putMessage(msg) {
      const list = sorted(msg.conv_id)
      const i = list.findIndex((m) => m.id === msg.id)
      const next = i >= 0 ? { ...list[i], ...msg } : msg
      if (i >= 0) list.splice(i, 1)
      // 列表一直有序，折半找位置：几千条的会话翻历史时一次写 50 条，每条都整列重排会卡
      let lo = 0
      let hi = list.length
      while (lo < hi) {
        const mid = (lo + hi) >> 1
        if (order(list[mid]!, next) <= 0) lo = mid + 1
        else hi = mid
      }
      list.splice(lo, 0, next)
    },
    async getMessage(convId, msgId) {
      return sorted(convId).find((m) => m.id === msgId)
    },
    async listMessages(convId) {
      return [...sorted(convId)]
    },
    async removeMessage(convId, msgId) {
      messages.set(convId, sorted(convId).filter((m) => m.id !== msgId))
    },
    async listPending() {
      return [...messages.values()].flat().filter((m) => m.p2p?.state === 'pending').sort((a, b) => order(a, b))
    },
    async pruneMessagesBefore(cutoffIso) {
      const cutoff = Date.parse(cutoffIso)
      if (Number.isNaN(cutoff)) return
      for (const [convId, list] of messages) {
        const kept = list.filter((m) => !m.created_at || Date.parse(m.created_at) >= cutoff)
        messages.set(convId, kept)
      }
    },
    async getLocalMaxSeq(convId) {
      return localMax.get(convId)
    },
    async setLocalMaxSeq(convId, seq) {
      localMax.set(convId, Math.max(seq, localMax.get(convId) ?? 0))
    },
    async getReadSeq(convId) {
      return readSeqs.get(convId)?.readSeq
    },
    async setReadSeq(convId, readSeq, unread) {
      const prev = readSeqs.get(convId)
      const next = Math.max(readSeq, prev?.readSeq ?? 0)
      readSeqs.set(convId, { readSeq: next, unread: unread ?? prev?.unread })
    },
    async putMemberReads(convId, reads) {
      const map = new Map((memberReads.get(convId) ?? []).map((r) => [r.user_id, r.read_seq]))
      for (const r of reads) map.set(r.user_id, Math.max(r.read_seq, map.get(r.user_id) ?? 0))
      memberReads.set(convId, [...map].map(([user_id, read_seq]) => ({ user_id, read_seq })))
    },
    async listMemberReads(convId) {
      return memberReads.get(convId) ?? []
    },
    async putContacts(list) {
      contacts = list
    },
    async listContacts() {
      return contacts
    },
    async replacePeers(list) {
      peers.clear()
      for (const p of list) peers.set(p.device_id, p)
    },
    async updatePeers(list, removed) {
      for (const p of list) peers.set(p.device_id, p)
      for (const r of removed) peers.delete(r.device_id)
    },
    async listPeers() {
      return [...peers.values()]
    },
    async getMeta(key) {
      return meta.get(key)
    },
    async putMeta(key, value) {
      if (value === undefined) meta.delete(key)
      else meta.set(key, value)
    },
    async clear() {
      convs.clear()
      messages.clear()
      localMax.clear()
      readSeqs.clear()
      memberReads.clear()
      contacts = []
      peers.clear()
      meta.clear()
    },
  }
}
