/**
 * 消息流行 → 消息行组件（MessageRow）要的显示数据：把姓名、时间、@ 片段、引用、已读人数、
 * 能做什么（引用、撤回）都在这里算好，行组件只负责显示和抛出事件。规则见 @im/core 的 present.ts。
 */
import {
  UNKNOWN_USER_NAME,
  aiCaption,
  appCopyText,
  appView,
  buildMessageRows,
  forwardWay,
  formatMessageTime,
  mentionNames,
  messageFile,
  messageSummary,
  messageTime,
  plainName,
  readStats,
  recordView,
  senderLabel,
  splitText,
  type AiTask,
  type AppView,
  type ConvCaps,
  type ForwardWay,
  type MessageFile,
  type RecordView,
  type StoredMessage,
  type UploadSnapshot,
  type TextSegment,
} from '@im/core'
import type { AISource, ConvMemberRead, MsgQuote, TextContent } from '@im/protocol'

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
  /** 群聊里本人发的消息：应读的人里已读、未读的用户 ID。 */
  read: { read: number[]; unread: number[] } | undefined
  /** 单聊里本人发的消息：对方读过没有。文件传输助手没有已读。 */
  peerRead?: boolean
  state: 'sending' | 'failed' | undefined
  error: string | undefined
  canQuote: boolean
  /** 能不能转发：any 逐条、合并都行，merged 只能合并成聊天记录，none 不能。 */
  forward: ForwardWay
  canRecall: boolean
  /** 本人消息的撤回时限（本机墙钟）；群主、群管理员撤回群里的消息没有时限，自己的也一样。 */
  recallDeadline: number | undefined
  /** 撤回时限（毫秒），说明文字用。 */
  recallWindowMs: number
  /** 直连消息的投递情况（代替已读人数）；已存档的没有。 */
  direct?: DeliveryVM
  /** 直连收发、服务器上还没有的文件：在本机的位置，或者可以向对方取。 */
  localFile?: { path?: string; sealed?: true; canReceive: boolean; refused?: true }
  /** AI 的回答、转发的 AI 内容。 */
  ai?: AiVM
  /** 服务端写库时间（毫秒）；提醒未读只对 3 天内的消息有效。 */
  createdAt: number
}

/** 重新回答哪个提问、按哪种模式；spaceIds：问文件库时原来指定的空间。 */
export interface AskAgain {
  msgId: string
  feature: string
  spaceIds?: number[]
}

/** AI 生成的内容（琥珀区块）。 */
export interface AiVM {
  text: string
  /** 还没写成消息的：排队、正在生成、等正式消息、没生成成。 */
  live?: 'queued' | 'streaming' | 'ended' | 'failed'
  /** 正在排队、生成时的说明。 */
  status?: string
  /** 没生成成的原因。 */
  problem?: string
  /** 底部的一行：参考了什么、“由 AI 生成，仅供参考”、模型来源。 */
  caption: string
  taskId?: string
  canStop: boolean
  /** 能重新生成时：哪个提问、哪种模式。 */
  again?: AskAgain
  /** 群里：被回答的提问。 */
  asked?: QuoteVM
  /** 问文件库的回答：出处，正文里的 [1] 对应 no。 */
  sources?: AISource[]
}

/** 消息流末尾的上传卡片：本会话里还没传完、还没变成消息的文件。 */
export interface UploadRowVM {
  kind: 'upload'
  key: string
  snap: UploadSnapshot
}

export type RowVM =
  | { kind: 'date'; key: string; label: string }
  | { kind: 'system'; key: string; text: string; canReedit: boolean; originalText: string; icon?: 'warn' }
  | MessageVM
  | UploadRowVM

export interface RowContext {
  meId: number
  nameOf: (id: number) => string | undefined
  roleOf: (id: number) => string | undefined
  caps: ConvCaps | undefined
  /** 群聊显示已读人数，单聊只写已读、未读，其他会话都没有。 */
  convType?: string
  reads: ConvMemberRead[]
  /** 服务器当前时间与本机墙钟（同一时刻取的），用来估算撤回时限。 */
  serverNow: number
  wallNow: number
  /** 后台设的撤回时限（毫秒）。 */
  recallWindowMs: number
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
  /** AI 对话、有 AI 回答的群；canAsk：这种模式现在能重新生成；busy：已经在重新生成的提问。 */
  ai?: { appId: number | undefined; group: boolean; canAsk: (feature: string) => boolean; busy?: ReadonlySet<string> }
  /** 本机的图片：换成能给 images.ts 用的 ID。 */
  localImage?: (path: string) => number
}

const REJECT_TEXT: Record<string, string> = {
  conv_not_found: '会话已不存在',
  not_member: '你已不在这个会话里',
  submitter_not_member: '已不在会话里',
  invalid_content: '内容不符合规则',
  cert_unknown: '这台电脑的直连证书无效',
  cert_expired: '这台电脑的直连证书已过期',
  cert_revoked: '这台电脑的直连证书已被吊销',
  id_conflict: '消息编号被占用',
}
/** 别人发来的：说的是发送者。 */
const THEIR_REJECT_TEXT: Record<string, string> = {
  not_member: '对方已不在这个会话里',
  submitter_not_member: '你已不在这个会话里',
  cert_unknown: '对方的直连证书无效',
  cert_expired: '对方的直连证书已过期',
  cert_revoked: '对方的直连证书已被吊销',
}

/** 直连消息的投递文字（docs/design/降级状态机.md §5）；别人发来的只在没能存档时有。 */
function delivery(msg: StoredMessage, ctx: RowContext): DeliveryVM | undefined {
  const { p2p } = msg
  if (!p2p || p2p.state === 'archived') return undefined
  const reason = p2p.reason ?? ''
  if (p2p.state === 'rejected') return { text: `未能存档：${(msg.sender_id !== ctx.meId && THEIR_REJECT_TEXT[reason]) || REJECT_TEXT[reason] || '服务器没有接收'}`, tone: 'bad' }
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
  const missing = !p2p.path && msg.sender_id !== ctx.meId
  // 服务端不给存档的不再收：发来的人可能已经不在会话里，或没有有效的证书
  const refused = missing && p2p.state === 'rejected'
  return { file: { ...file, id }, localFile: { path: p2p.path, sealed: p2p.sealed, canReceive: missing && !!p2p.raw && !refused, ...(refused && { refused }) } }
}

function quoteVM(quote: MsgQuote | undefined, byId: Map<string, StoredMessage>, ctx: RowContext): QuoteVM | undefined {
  if (!quote?.msg_id) return undefined
  const target = byId.get(quote.msg_id)
  // 服务端补全过的引用带着序号，这时没有摘要就是原消息撤回了，不管它在不在本机
  const recalled = !!target?.recalled || (quote.seq !== undefined && !quote.summary)
  // 还没发出去的只有消息 ID：发送者看本机的原消息
  const from = quote.sender_id === undefined && target ? target : quote
  const who =
    from.sender_kind === 'app' || from.sender_kind === 'robot'
      ? senderLabel({ sender_kind: from.sender_kind, sender_id: from.sender_id }, ctx.nameOf)
      : from.sender_id === ctx.meId
        ? '我'
        : (ctx.nameOf(from.sender_id ?? 0) ?? UNKNOWN_USER_NAME)
  // 被引用的消息过了保留期（只有服务端知道）、撤回后只显示提示，不再显示摘要（messages.md）
  const text = quote.expired
    ? '原消息已过保留期'
    : recalled
      ? '该消息已撤回'
      : (quote.summary ?? messageSummary(target ?? { kind: quote.kind ?? '', content: undefined, sender_kind: quote.sender_kind }))
  return { who, text: plainName(text), seq: quote.seq, msgId: quote.msg_id }
}

/** 被回答的提问；不在本机时只写是谁问的。 */
function askedVM(to: { msg_id: string; seq: number; sender_id: number }, byId: Map<string, StoredMessage>, ctx: RowContext): QuoteVM {
  const target = byId.get(to.msg_id)
  const text = target?.recalled ? '该消息已撤回' : target ? messageSummary(target) : '查看提问'
  return { who: to.sender_id === ctx.meId ? '我' : (ctx.nameOf(to.sender_id) ?? UNKNOWN_USER_NAME), text, seq: to.seq, msgId: to.msg_id }
}

function aiVM(msg: StoredMessage, text: string, byId: Map<string, StoredMessage>, ctx: RowContext): AiVM | undefined {
  const meta = msg.ai
  if (!meta || msg.recalled) return undefined
  const to = msg.sender_kind === 'app' ? meta.reply_to : undefined
  return {
    text,
    caption: aiCaption(meta),
    canStop: false,
    again: to && !byId.get(to.msg_id)?.recalled && ctx.ai?.canAsk(meta.feature) && !ctx.ai.group && !ctx.ai.busy?.has(to.msg_id) ? { msgId: to.msg_id, feature: meta.feature, ...(meta.kb?.space_ids?.length && { spaceIds: meta.kb.space_ids }) } : undefined,
    asked: to && ctx.ai?.group ? askedVM(to, byId, ctx) : undefined,
    ...(meta.sources?.length && { sources: meta.sources }),
  }
}

/** 切好的正文：消息行经常整个重算，内容和 @ 到的名字没变就不重切。 */
const segmented = new WeakMap<TextContent, { text: string; names: string; segments: TextSegment[] }>()

function segmentsOf(content: TextContent, ctx: RowContext): TextSegment[] {
  const mentions = mentionNames(content, ctx.nameOf)
  const { text } = content
  const names = JSON.stringify(mentions)
  const known = segmented.get(content)
  if (known && known.text === text && known.names === names) return known.segments
  const segments = splitText(text, mentions)
  segmented.set(content, { text, names, segments })
  return segments
}

function messageVM(msg: StoredMessage, byId: Map<string, StoredMessage>, ctx: RowContext): MessageVM {
  const mine = msg.sender_kind === 'user' && msg.sender_id === ctx.meId
  const isText = msg.kind === 'text'
  const content = (msg.content ?? {}) as TextContent
  const senderKind = msg.sender_kind
  const ai = msg.ai !== undefined
  // 应用、机器人的 ID 和用户的 ID 各自编号，会重复
  const role = senderKind === 'user' ? ctx.roleOf(msg.sender_id ?? 0) : undefined
  const createdAt = messageTime(msg)
  const anyTime = (ctx.caps?.canRecallAny ?? false) && senderKind !== 'system' && !msg.local
  const recallDeadline =
    mine && !anyTime && !msg.local && createdAt && msg.p2p?.state !== 'pending' ? ctx.wallNow + (createdAt + ctx.recallWindowMs - ctx.serverNow) : undefined
  const canRecall = recallDeadline !== undefined ? recallDeadline > ctx.wallNow : anyTime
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
    segments: isText ? segmentsOf(content, ctx) : [],
    summary: isText ? '' : messageSummary(msg),
    ...fileOf(msg, ctx),
    direct: mine || msg.p2p?.state === 'rejected' ? delivery(msg, ctx) : undefined,
    app,
    ai: aiVM(msg, isText ? content.text : app?.kind === 'markdown' ? app.text : messageSummary(msg), byId, ctx),
    record: recordView(msg.kind, msg.content),
    quote: quoteVM(content.quote, byId, ctx),
    read: ctx.convType === 'group' ? reads : undefined,
    peerRead: ctx.convType === 'direct' && reads && reads.read.length + reads.unread.length ? reads.read.length > 0 : undefined,
    state: msg.local?.status,
    error: msg.local?.error,
    // 服务端没有的消息引用了也发不出去；还在发的排在前面，会先到。连着服务器时，还没有序号的直连消息也没有
    canQuote: senderKind !== 'system' && msg.local?.status !== 'failed' && msg.p2p?.state !== 'rejected' && !(ctx.direct?.connected && msg.p2p?.state === 'pending' && msg.seq === undefined) && !!ctx.caps?.canSend,
    forward: forwardWay(msg),
    canRecall: canRecall && msg.seq !== undefined,
    recallDeadline,
    recallWindowMs: ctx.recallWindowMs,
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
    if (row.kind === 'system') return { kind: 'system', key: row.key, text: row.text, canReedit: row.canReedit && ctx.caps?.canSend !== false, originalText: row.originalText }
    return messageVM(row.msg, byId, ctx)
  })
  const since = ctx.direct?.since
  if (since) {
    // “服务器连接中断，已切换到局域网直连”：放在切换之后的第一条消息前面
    const i = out.findIndex((r) => r.kind === 'message' && r.createdAt > since)
    out.splice(i < 0 ? out.length : i, 0, {
      kind: 'system', key: `direct:${since}`, text: `${formatMessageTime(since, ctx.wallNow)} 服务器连接中断，已切换到局域网直连`, canReedit: false, originalText: '', icon: 'warn',
    })
  }
  return out
}

/** 没有位置的：轮到了，正在读前面的对话、分段总结。 */
export function queueText(pos: number | undefined, mine: boolean): string {
  return !pos ? '正在准备…' : pos > 1 ? `排队中，前面还有 ${pos - 1} 人` : `排队中，下一个就${mine ? '是你' : '到'}`
}

/**
 * 把还没写成消息的回答接进来：正在排队、生成的在末尾，没生成成的放在提问下面。
 * 正式消息到了（ID 就是任务的 msgId）就由它代替；一个字没生成就停下的、别人在群里没问成的、提问撤回了的不显示。
 */
export function withAiTasks(rows: RowVM[], messages: StoredMessage[], tasks: readonly AiTask[], ctx: RowContext): RowVM[] {
  if (!ctx.ai || !tasks.length) return rows
  const byId = new Map(messages.map((m) => [m.id, m]))
  const written = new Set(messages.map((m) => m.ai?.task_id))
  const out = [...rows]
  for (const t of tasks) {
    if (t.feature === 'summary' || t.feature === 'writing') continue // 不写入会话，另外显示
    if (written.has(t.id) || (t.msgId && byId.has(t.msgId))) continue
    if (t.replyTo && byId.get(t.replyTo.msg_id)?.recalled) continue // 断线时撤回的，补齐消息后才知道
    const mine = !ctx.ai.group || t.replyTo?.sender_id === ctx.meId
    const live = t.state === 'error' ? 'failed' : t.state === 'queued' || t.state === 'streaming' ? t.state : 'ended'
    if (live === 'failed' ? !mine : live === 'ended' && !t.text) continue
    const key = t.msgId ?? `ai:${t.id}`
    const vm = messageVM(
      {
        conv_id: t.convId ?? 0, id: key, sender_kind: 'app', sender_id: ctx.ai.appId, kind: 'markdown', content: { text: t.text }, hlc: '0', created_at: new Date(t.since).toISOString(),
        ai: { task_id: t.id, feature: t.feature, model: t.model!, finish: t.state === 'streaming' ? '' : t.state, reply_to: t.replyTo },
      },
      byId,
      ctx,
    )
    const ai: AiVM = {
      ...vm.ai!,
      live,
      taskId: t.id,
      canStop: mine && (live === 'queued' || live === 'streaming'),
      status: live === 'queued' ? queueText(t.queuePos, mine) : live === 'streaming' ? '正在生成…' : undefined,
      problem: live === 'failed' ? (t.err?.msg ?? '生成中断，请重试') : undefined,
      again: live === 'failed' && vm.ai!.again ? { ...vm.ai!.again, ...(t.spaceIds?.length && { spaceIds: t.spaceIds }) } : undefined,
    }
    const row: MessageVM = { ...vm, ai, copy: '', canQuote: false, canRecall: false }
    const at = live === 'failed' && t.replyTo ? out.findIndex((r) => r.key === t.replyTo!.msg_id) : -1
    out.splice(at < 0 ? out.length : at + 1, 0, row)
  }
  return out
}

/** 上传卡片行。 */
export function uploadRows(snaps: UploadSnapshot[]): UploadRowVM[] {
  return snaps.map((snap) => ({ kind: 'upload', key: `upload:${snap.id}`, snap }))
}
