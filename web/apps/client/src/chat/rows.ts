/**
 * 消息流行 → 消息行组件（MessageRow）要的显示数据：把姓名、时间、@ 片段、引用、已读人数、
 * 能做什么（引用、撤回）都在这里算好，行组件只负责显示和抛出事件。规则见 @im/core 的 present.ts。
 */
import {
  RECALL_WINDOW_MS,
  UNKNOWN_USER_NAME,
  appCopyText,
  appView,
  buildMessageRows,
  forwardWay,
  formatMessageTime,
  mentionNames,
  messageFile,
  messageSummary,
  messageTime,
  readStats,
  recordView,
  senderLabel,
  splitText,
  type AppView,
  type ConvCaps,
  type ForwardWay,
  type MessageFile,
  type RecordView,
  type StoredMessage,
  type UploadSnapshot,
  type TextSegment,
} from '@im/core'
import type { ConvMemberRead, MsgQuote, TextContent } from '@im/protocol'

export interface QuoteVM {
  who: string
  text: string
  seq: number | undefined
  msgId: string
}

export interface DeliveryVM {
  text: string
  tone: 'ok' | 'q' | 'bad'
}

export interface MessageVM {
  kind: 'message'
  key: string
  seq: number | undefined
  mine: boolean
  senderId: number | undefined
  senderKind: string | undefined
  senderName: string
  /** '' 或“群管理员”（原型只标管理员）。 */
  roleTag: '' | '群管理员'
  /** 应用、机器人、AI 回答的标签；普通人的消息为空。 */
  tag: '' | '应用' | '机器人' | 'AI'
  time: string
  /** 原文；非文字消息是摘要。 */
  text: string
  /** “复制”得到的文字；不能复制的为空。 */
  copy: string
  /** 文字消息按 @、链接切好的片段；非文字消息为空。 */
  segments: TextSegment[]
  /** 非文字消息的摘要；文字消息为空。 */
  summary: string
  /** 图片、文件、表情消息的文件；其他类型为 undefined。 */
  file: MessageFile | undefined
  /** 应用的图标。 */
  icon?: string
  /** 卡片底部“来自 …”：应用名称，或者机器人的说明。 */
  from: string
  /** 应用、机器人发的 Markdown、链接、卡片，和转发的 AI 回答。 */
  app: AppView | undefined
  /** 聊天记录消息：标题和前几条。 */
  record: RecordView | undefined
  quote: QuoteVM | undefined
  /** 本人发的消息：应读的人里已读、未读的用户 ID。 */
  read: { read: number[]; unread: number[] } | undefined
  state: 'sending' | 'failed' | undefined
  error: string | undefined
  canQuote: boolean
  /** 能不能转发：any 逐条、合并都行，merged 只能合并成聊天记录，none 不能。 */
  forward: ForwardWay
  canRecall: boolean
  /** 本人消息的撤回时限（本机墙钟）；群主、群管理员撤回他人的消息没有时限。 */
  recallDeadline: number | undefined
  /** 直连消息的投递情况（代替已读人数）；已存档的没有。 */
  direct?: DeliveryVM
  /** 直连收发、服务器上还没有的文件：在本机的位置，或者可以向对方取。 */
  localFile?: { path?: string; sealed?: true; canReceive: boolean }
  /** 服务端写库时间（毫秒）；提醒未读只对 3 天内的消息有效。 */
  createdAt: number
}

/** 消息流末尾的上传卡片：本会话里还没传完、还没变成消息的文件。 */
export interface UploadRowVM {
  kind: 'upload'
  key: string
  snap: UploadSnapshot
}

export type RowVM =
  | { kind: 'date'; key: string; label: string }
  | { kind: 'system'; key: string; text: string; canReedit: boolean; originalText: string; icon?: 'direct' }
  | MessageVM
  | UploadRowVM

export interface RowContext {
  meId: number
  nameOf: (id: number) => string | undefined
  roleOf: (id: number) => string | undefined
  caps: ConvCaps | undefined
  reads: ConvMemberRead[]
  /** 服务器当前时间与本机墙钟（同一时刻取的），用来估算撤回时限。 */
  serverNow: number
  wallNow: number
  /** 本人撤回的文字消息原文（“重新编辑”用）。 */
  originalText: (msgId: string) => string | undefined
  /** 应用、机器人的图标和说明。 */
  appSender?: (kind: string | undefined, id: number | undefined) => { icon?: string; from?: string }
  /** 降级时、恢复后补传时给出。 */
  direct?: {
    convType: string | undefined
    /** 连着服务器：还没补传的等着补传，不是等对方上线。 */
    connected: boolean
    /** 本机现在能直连。 */
    on: boolean
    /** 切换到直连的时间；没切到直连为 0。 */
    since: number
  }
  /** 本机的图片：换成能给 images.ts 用的 ID。 */
  localImage?: (path: string) => number
}

const REJECT_TEXT: Record<string, string> = {
  conv_not_found: '会话已不存在',
  not_member: '发送时已不在会话里',
  submitter_not_member: '已不在会话里',
  invalid_content: '内容不符合规则',
  cert_unknown: '这台电脑的直连证书无效',
  cert_expired: '这台电脑的直连证书已过期',
  cert_revoked: '这台电脑的直连证书已被吊销',
}

/** 本人直连消息的投递文字（docs/design/降级状态机.md §5）。 */
function delivery(msg: StoredMessage, ctx: RowContext): DeliveryVM | undefined {
  const { p2p } = msg
  if (!p2p || p2p.state === 'archived') return undefined
  if (p2p.state === 'rejected') return { text: `未能存档：${REJECT_TEXT[p2p.reason ?? ''] ?? '服务器没有接收'}`, tone: 'bad' }
  const people = new Set((p2p.acks ?? []).filter((a) => a.user_id !== ctx.meId).map((a) => a.user_id)).size
  const type = ctx.direct?.convType
  if (ctx.direct?.connected) return { text: people ? '已送达 · 待补传到服务器' : '待补传到服务器', tone: 'q' }
  if (type === 'self') return p2p.acks?.length ? { text: '已送达 · 直连', tone: 'ok' } : { text: '已保存在本机', tone: 'q' }
  if (people) return { text: type === 'group' ? `已送达 ${people} 人 · 直连` : '已送达 · 直连', tone: 'ok' }
  if (type === 'group') return { text: '等服务器恢复后送达', tone: 'q' }
  return p2p.refused?.some((r) => r.user_id !== ctx.meId) ? { text: '对方没有接收', tone: 'bad' } : { text: ctx.direct?.on ? '等待对方上线' : '等服务器恢复后送达', tone: 'q' }
}

function fileOf(msg: StoredMessage, ctx: RowContext): Pick<MessageVM, 'file' | 'localFile'> {
  const file = messageFile(msg.kind, msg.content)
  const { p2p } = msg
  if (!file || file.id || !p2p) return { file, localFile: undefined }
  const id = p2p.path && file.kind === 'image' ? (ctx.localImage?.(p2p.path) ?? 0) : 0
  return { file: { ...file, id }, localFile: { path: p2p.path, sealed: p2p.sealed, canReceive: !p2p.path && !!p2p.raw && msg.sender_id !== ctx.meId } }
}

function quoteVM(quote: MsgQuote | undefined, byId: Map<string, StoredMessage>, ctx: RowContext): QuoteVM | undefined {
  if (!quote?.msg_id) return undefined
  const target = byId.get(quote.msg_id)
  const recalled = !!target?.recalled
  const who =
    quote.sender_kind === 'app' || quote.sender_kind === 'robot'
      ? senderLabel({ sender_kind: quote.sender_kind, sender_id: quote.sender_id }, ctx.nameOf)
      : quote.sender_id === ctx.meId
        ? '我'
        : (ctx.nameOf(quote.sender_id ?? 0) ?? UNKNOWN_USER_NAME)
  // 被引用的消息撤回后只显示提示，不再显示摘要（messages.md）
  const text = recalled
    ? '该消息已撤回'
    : (quote.summary ?? messageSummary(target ?? { kind: quote.kind ?? '', content: undefined, sender_kind: quote.sender_kind }))
  return { who, text, seq: quote.seq, msgId: quote.msg_id }
}

function messageVM(msg: StoredMessage, byId: Map<string, StoredMessage>, ctx: RowContext): MessageVM {
  const mine = msg.sender_kind === 'user' && msg.sender_id === ctx.meId
  const isText = msg.kind === 'text'
  const content = (msg.content ?? {}) as TextContent
  const senderKind = msg.sender_kind
  const ai = (msg as { ai?: unknown }).ai !== undefined
  // 应用、机器人的 ID 和用户的 ID 各自编号，会重复
  const role = senderKind === 'user' ? ctx.roleOf(msg.sender_id ?? 0) : undefined
  const createdAt = messageTime(msg)
  const recallDeadline =
    mine && !msg.local && createdAt && msg.p2p?.state !== 'pending' ? ctx.wallNow + (createdAt + RECALL_WINDOW_MS - ctx.serverNow) : undefined
  const canRecall = recallDeadline !== undefined ? recallDeadline > ctx.wallNow : (ctx.caps?.canRecallAny ?? false) && senderKind !== 'system'
  const reads =
    mine && msg.seq !== undefined && ctx.reads.length && !msg.local
      ? readStats(msg.seq, ctx.meId, ctx.reads)
      : undefined
  const app = appView(msg.kind, msg.content)
  const sender = ctx.appSender?.(senderKind, msg.sender_id)
  const senderName = senderLabel(msg, ctx.nameOf)
  return {
    kind: 'message',
    key: msg.id,
    seq: msg.seq,
    mine,
    senderId: msg.sender_id,
    senderKind,
    senderName,
    icon: sender?.icon,
    from: sender?.from || senderName,
    roleTag: role === 'admin' ? '群管理员' : '',
    tag: ai ? 'AI' : senderKind === 'app' ? '应用' : senderKind === 'robot' ? '机器人' : '',
    time: formatMessageTime(createdAt, ctx.wallNow),
    text: isText ? content.text : messageSummary(msg),
    copy: isText ? content.text : app ? appCopyText(app) : '',
    segments: isText ? splitText(content.text, mentionNames(content, ctx.nameOf)) : [],
    summary: isText ? '' : messageSummary(msg),
    ...fileOf(msg, ctx),
    direct: mine ? delivery(msg, ctx) : undefined,
    app,
    record: recordView(msg.kind, msg.content),
    quote: quoteVM(content.quote, byId, ctx),
    read: reads,
    state: msg.local?.status,
    error: msg.local?.error,
    canQuote: senderKind !== 'system' && !!ctx.caps?.canSend,
    forward: forwardWay(msg),
    canRecall: canRecall && msg.seq !== undefined,
    recallDeadline,
    createdAt,
  }
}

/** 把一个会话的消息排成要显示的行（日期分隔线、系统提示、消息）；上传卡片由聊天区接在末尾。 */
export function buildRows(messages: StoredMessage[], ctx: RowContext): RowVM[] {
  const byId = new Map(messages.map((m) => [m.id, m]))
  const rows = buildMessageRows(messages, {
    meId: ctx.meId,
    nameOf: ctx.nameOf,
    roleOf: ctx.roleOf,
    now: ctx.wallNow,
    originalText: ctx.originalText,
  })
  const out = rows.map((row): RowVM => {
    if (row.kind === 'date') return { kind: 'date', key: row.key, label: row.label }
    if (row.kind === 'system') return { kind: 'system', key: row.key, text: row.text, canReedit: row.canReedit, originalText: row.originalText }
    return messageVM(row.msg, byId, ctx)
  })
  const since = ctx.direct?.since
  if (since) {
    // “服务器连接中断，已切换到局域网直连”：放在切换之后的第一条消息前面
    const i = out.findIndex((r) => r.kind === 'message' && r.createdAt > since)
    out.splice(i < 0 ? out.length : i, 0, {
      kind: 'system', key: `direct:${since}`, text: `${formatMessageTime(since, ctx.wallNow)} 服务器连接中断，已切换到局域网直连`, canReedit: false, originalText: '', icon: 'direct',
    })
  }
  return out
}

/** 上传卡片行。 */
export function uploadRows(snaps: UploadSnapshot[]): UploadRowVM[] {
  return snaps.map((snap) => ({ kind: 'upload', key: `upload:${snap.id}`, snap }))
}
