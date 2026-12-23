/**
 * 消息流行 → 消息行组件（MessageRow）要的显示数据：把姓名、时间、@ 片段、引用、已读人数、
 * 能做什么（引用、撤回）都在这里算好，行组件只负责显示和抛出事件。规则见 @im/core 的 present.ts。
 */
import {
  RECALL_WINDOW_MS,
  UNKNOWN_USER_NAME,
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
  /** 原文（复制、引用用）；非文字消息是摘要。 */
  text: string
  /** 文字消息按 @、链接切好的片段；非文字消息为空。 */
  segments: TextSegment[]
  /** 非文字消息的摘要；文字消息为空。 */
  summary: string
  /** 图片、文件、表情消息的文件；其他类型为 undefined。 */
  file: MessageFile | undefined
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
  | { kind: 'system'; key: string; text: string; canReedit: boolean; originalText: string }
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
  const role = ctx.roleOf(msg.sender_id ?? 0)
  const createdAt = messageTime(msg)
  const recallDeadline =
    mine && !msg.local && createdAt ? ctx.wallNow + (createdAt + RECALL_WINDOW_MS - ctx.serverNow) : undefined
  const canRecall = recallDeadline !== undefined ? recallDeadline > ctx.wallNow : (ctx.caps?.canRecallAny ?? false) && senderKind === 'user'
  const reads =
    mine && msg.seq !== undefined && ctx.reads.length && !msg.local
      ? readStats(msg.seq, ctx.meId, ctx.reads)
      : undefined
  return {
    kind: 'message',
    key: msg.id,
    seq: msg.seq,
    mine,
    senderId: msg.sender_id,
    senderKind,
    senderName: senderLabel(msg, ctx.nameOf),
    roleTag: role === 'admin' ? '群管理员' : '',
    tag: ai ? 'AI' : senderKind === 'app' ? '应用' : senderKind === 'robot' ? '机器人' : '',
    time: formatMessageTime(createdAt, ctx.wallNow),
    text: isText ? content.text : messageSummary(msg),
    segments: isText ? splitText(content.text, mentionNames(content, ctx.nameOf)) : [],
    summary: isText ? '' : messageSummary(msg),
    file: messageFile(msg.kind, msg.content),
    record: recordView(msg.kind, msg.content),
    quote: quoteVM(content.quote, byId, ctx),
    read: reads,
    state: msg.local?.status,
    error: msg.local?.error,
    canQuote: senderKind !== 'system',
    forward: forwardWay(msg),
    canRecall: (mine || senderKind === 'user') && canRecall,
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
  return rows.map((row): RowVM => {
    if (row.kind === 'date') return { kind: 'date', key: row.key, label: row.label }
    if (row.kind === 'system') return { kind: 'system', key: row.key, text: row.text, canReedit: row.canReedit, originalText: row.originalText }
    return messageVM(row.msg, byId, ctx)
  })
}

/** 上传卡片行。 */
export function uploadRows(snaps: UploadSnapshot[]): UploadRowVM[] {
  return snaps.map((snap) => ({ kind: 'upload', key: `upload:${snap.id}`, snap }))
}
