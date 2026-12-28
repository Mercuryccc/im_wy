/**
 * 界面展示用的纯函数（主界面、通讯录、会话列表与文本聊天交付项）：
 * 会话标题与摘要、时间、system 提示行、权限、@ 与链接的切分、已读名单。
 * 规则出自 docs/api/messages.md、http/convs.md、ws.md；不依赖 Vue。
 */
import type { ConvMemberRead, SystemContent, TextContent } from '@im/protocol'
import { plainName } from './file-name'
import { trimUrl } from './markdown'
import type { StoredConversation, StoredMessage } from './store-adapter'

export const UNKNOWN_MSG_TEXT = '[暂不支持的消息，请升级客户端]'
export const SELF_CONV_TITLE = '文件传输助手'
export const UNKNOWN_USER_NAME = '某同事'

/** 撤回时限的默认值（2 分钟）：还没取到服务端的时用它（ImClient.onRecallWindow）。 */
export const RECALL_WINDOW_MS = 120_000

/** 撤回时限的说法：“2 分钟”“1 小时”“1 小时 30 分钟”（后台按整分钟设，最长 24 小时）。 */
export function recallWindowText(ms: number): string {
  const minutes = Math.round(ms / 60_000)
  const [h, m] = [Math.floor(minutes / 60), minutes % 60]
  return [h && `${h} 小时`, (m || !h) && `${m} 分钟`].filter(Boolean).join(' ')
}

// ---- 会话与消息的标题、摘要 ----

/** 应用、机器人的名称从哪里取（界面接上，见 client 的 im/apps.ts）；没接上、没查到时显示类别。 */
export const appNames: { app?: (id: number) => string | undefined; robot?: (id: number) => string | undefined } = {}

/** 会话的显示名称：群用群名，单聊用对方姓名，AI 对话用标题，应用会话用应用名称，文件传输助手固定文字。 */
export function conversationTitle(conv: Pick<StoredConversation, 'type' | 'name' | 'title' | 'peer_user' | 'peer_app_id'>): string {
  switch (conv.type) {
    case 'group':
      return conv.name || '群聊'
    case 'direct':
      return conv.peer_user?.display_name || UNKNOWN_USER_NAME
    case 'self':
      return SELF_CONV_TITLE
    default:
      return conv.title || appNames.app?.(conv.peer_app_id ?? 0) || '应用通知'
  }
}

/** 单条消息的摘要（会话列表、引用回复、转发通知共用），文字取前 50 字。 */
export function messageSummary(msg: Pick<StoredMessage, 'kind' | 'content' | 'recalled' | 'sender_kind'>): string {
  if (msg.recalled) return '撤回了一条消息'
  if (msg.sender_kind === 'system') return '系统消息'
  const c = (msg.content ?? {}) as Record<string, unknown>
  switch (msg.kind) {
    case 'text': {
      const text = String(c.text ?? '')
      return text.length > 50 ? `${text.slice(0, 50)}…` : text
    }
    case 'image':
      return '[图片]'
    case 'file':
      return `[文件] ${String(c.file && typeof c.file === 'object' ? plainName((c.file as { name?: string }).name ?? '') : '')}`.trim()
    case 'sticker':
      return '[表情]'
    case 'markdown':
      return String(c.title ?? clip(String(c.text ?? '')))
    case 'link':
      return `[链接] ${String(c.title ?? '')}`
    case 'card':
      return `[卡片] ${String(c.title ?? '')}`
    case 'chat_record':
      return `[聊天记录] ${String(c.title ?? '')}`
    default:
      return UNKNOWN_MSG_TEXT
  }
}

function clip(text: string): string {
  return text.length > 50 ? `${text.slice(0, 50)}…` : text
}

/** 文件大小（原型 Search：180 KB、1.2 MB、3 GB）；没有大小时返回空串。 */
export function formatFileSize(bytes: number | undefined): string {
  if (!bytes || bytes < 0) return ''
  if (bytes < 1024) return `${bytes} B`
  const kb = bytes / 1024
  if (kb < 1024) return `${Math.ceil(kb)} KB`
  const mb = kb / 1024
  if (mb < 1024) return `${Number(mb.toFixed(1))} MB`
  return `${Number((mb / 1024).toFixed(1))} GB`
}

/** 文件图标：类名是设计规范里的 .doc / .xls / .pdf（其余为空，界面用中性色），标签是图标上的字。 */
export interface FileBadge {
  cls: string
  label: string
}

const FILE_BADGES: Array<[RegExp, RegExp | undefined, string, string]> = [
  [/\.(docx?|rtf)$/i, /msword|wordprocessingml|rtf/, 'doc', 'DOC'],
  [/\.(xlsx?|csv)$/i, /excel|spreadsheetml|csv/, 'xls', 'XLS'],
  [/\.pdf$/i, /pdf/, 'pdf', 'PDF'],
]

/** 按扩展名（其次按 MIME）判断文件图标；认不出的类型标签用扩展名（最多 4 个字母），没有扩展名是 FILE。 */
export function fileBadge(name: string | undefined, mime?: string): FileBadge {
  const known = FILE_BADGES.find(([ext, type]) => (name && ext.test(name)) || (!!mime && !!type && type.test(mime)))
  if (known) return { cls: known[2]!, label: known[3]! }
  const ext = /\.([a-z0-9]{1,4})$/i.exec(name ?? '')?.[1]
  return { cls: '', label: ext ? ext.toUpperCase() : 'FILE' }
}

/** 发送者的显示名：用户取通讯录姓名（取不到“某同事”）；应用、机器人用登记的名称。 */
export function senderLabel(msg: Pick<StoredMessage, 'sender_kind' | 'sender_id'>, nameOf: (id: number) => string | undefined): string {
  if (msg.sender_kind === 'app') return appNames.app?.(msg.sender_id ?? 0) || '应用'
  if (msg.sender_kind === 'robot') return appNames.robot?.(msg.sender_id ?? 0) || '机器人'
  if (msg.sender_kind === 'system') return ''
  return nameOf(msg.sender_id ?? 0) || UNKNOWN_USER_NAME
}

/** 会话列表里的一行摘要：群里带“发送者姓名：”，本人发的显示“我：”。 */
export function conversationPreview(
  conv: StoredConversation,
  ctx: { meId: number; nameOf: (id: number) => string | undefined },
): string {
  const last = conv.last_msg as StoredMessage | undefined
  if (!last) return ''
  // 能撤回别人消息的只有群主和群管理员；列表里没有成员名单，不用查
  const recalledText = (msg: Pick<StoredMessage, 'recalled' | 'sender_id' | 'sender_kind'>) => recallText(msg, { ...ctx, roleOf: () => 'admin' })
  if (last.sender_kind === 'system') {
    const c = (last.content ?? {}) as SystemContent
    if (c.event === 'recall') {
      return recalledText({ recalled: { by_kind: c.actor_kind, by: c.actor_id ?? 0, at: '' }, sender_kind: c.msg_sender_kind ?? 'user', sender_id: c.msg_sender_id })
    }
    return systemMessageText(c, { meId: ctx.meId, nameOf: ctx.nameOf })
  }
  if (last.recalled) return recalledText(last)
  // 知识库的回答写出处，比正文开头有用（ai.md「入口」）
  const source = conv.type !== 'app' ? undefined : last.ai?.sources?.[0]
  if (source) return `出处：${source.file_name}${source.page ? ` 第 ${source.page} 页` : ''}`
  const summary = messageSummary(last)
  if (conv.type !== 'group') return summary
  const sender = last.sender_kind === 'user' ? (last.sender_id === ctx.meId ? '我' : senderLabel(last, ctx.nameOf)) : senderLabel(last, ctx.nameOf)
  return `${sender}：${summary}`
}

/**
 * 消息时间：优先服务端写库时间，没有时取 HLC 的高 48 位（本地发送中的消息）。
 * 降级消息的写库时间是补传入库的时间，不是发出的时间，所以也取 HLC。
 */
export function messageTime(msg: Pick<StoredMessage, 'created_at' | 'hlc' | 'origin'>): number {
  if (msg.created_at && msg.origin !== 'p2p') {
    const t = Date.parse(msg.created_at)
    if (!Number.isNaN(t)) return t
  }
  return Number(BigInt(msg.hlc) >> 16n)
}

// ---- 时间格式（原型：今天 10:42 · 昨天 · 周一 · 12 月 11 日）----

const WEEKDAYS = ['周日', '周一', '周二', '周三', '周四', '周五', '周六']
const DAY_MS = 86_400_000

function startOfDay(d: Date): number {
  return new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime()
}

function pad(n: number): string {
  return String(n).padStart(2, '0')
}

export function formatClock(ms: number): string {
  const d = new Date(ms)
  return `${pad(d.getHours())}:${pad(d.getMinutes())}`
}

function dayDiff(ms: number, now: number): number {
  return Math.round((startOfDay(new Date(now)) - startOfDay(new Date(ms))) / DAY_MS)
}

function dateLabel(ms: number, now: number): string {
  const d = new Date(ms)
  const nowYear = new Date(now).getFullYear()
  return d.getFullYear() === nowYear ? `${d.getMonth() + 1} 月 ${d.getDate()} 日` : `${d.getFullYear()} 年 ${d.getMonth() + 1} 月 ${d.getDate()} 日`
}

/** 会话列表的时间：10:42 / 昨天 / 周一 / 12 月 11 日 / 2025 年 12 月 11 日；没有时间的不显示。 */
export function formatListTime(ms: number, now = Date.now()): string {
  if (!ms) return '' // 还没有消息，或都过了保留期
  const diff = dayDiff(ms, now)
  if (diff <= 0) return formatClock(ms)
  if (diff === 1) return '昨天'
  if (diff < 7) return WEEKDAYS[new Date(ms).getDay()]!
  return dateLabel(ms, now)
}

/** 消息流里的日期分隔线：今天 / 昨天 / 12 月 10 日 / 2025 年 12 月 10 日。 */
export function dayLabel(ms: number, now = Date.now()): string {
  const diff = dayDiff(ms, now)
  if (diff <= 0) return '今天'
  if (diff === 1) return '昨天'
  return dateLabel(ms, now)
}

/** 消息气泡旁的时间：10:42 / 昨天 17:48 / 12 月 10 日 09:12。 */
export function formatMessageTime(ms: number, now = Date.now()): string {
  const diff = dayDiff(ms, now)
  if (diff <= 0) return formatClock(ms)
  if (diff === 1) return `昨天 ${formatClock(ms)}`
  return `${dateLabel(ms, now)} ${formatClock(ms)}`
}

// ---- system 提示行（messages.md「system」）----

export interface SystemTextContext {
  meId: number
  /** 按 ID 取姓名；取不到显示“某同事”。 */
  nameOf: (id: number) => string | undefined
  /** 撤回人的群角色（显示“（群管理员）”）；单聊、非群不传。 */
  roleOf?: (userId: number) => string | undefined
}

function actorName(id: number | undefined, ctx: SystemTextContext): string {
  if (id === undefined || id === 0) return ''
  return id === ctx.meId ? '你' : ctx.nameOf(id) || UNKNOWN_USER_NAME
}

/**
 * 被操作的人，本人在其中时“你”在最前。不超过 10 人全部列出，更多时写“张伟、李娜、王强等 1000 人”。
 * 两人以上查不到姓名时只列查得到的，一个都查不到就只写人数，不连写“某同事”。
 */
function targetNames(ids: number[], ctx: SystemTextContext): string {
  const all = ids.length <= 10
  const known: string[] = ids.includes(ctx.meId) ? ['你'] : []
  for (const id of ids) {
    if (!all && known.length === 3) break
    const name = id !== ctx.meId && ctx.nameOf(id)
    if (name) known.push(name)
  }
  if (all && known.length >= ids.length - 1) {
    return [...(ids.includes(ctx.meId) ? ['你'] : []), ...ids.filter((id) => id !== ctx.meId).map((id) => actorName(id, ctx))].join('、')
  }
  if (known.length === 1 && known[0] === '你') return `你和另外 ${ids.length - 1} 人`
  return known.length ? `${known.join('、')}等 ${ids.length} 人` : `${ids.length} 人`
}

/** 除 system·recall 之外的系统事件文字；recall 事件不单独成行，见 recallText。 */
export function systemMessageText(content: SystemContent, ctx: SystemTextContext): string {
  const actor = actorName(content.actor_id, ctx)
  const targets = content.user_ids ?? []
  const meTargeted = targets.includes(ctx.meId)
  const list = targetNames(targets, ctx)
  switch (content.event) {
    case 'group_created':
      if (!actor) return '部门群已建立'
      return meTargeted ? `${actor}邀请你加入了群聊` : `${actor}创建了群聊`
    case 'members_added':
      return !actor ? `${list}加入了部门群` : `${actor}邀请${list}加入了群聊`
    case 'member_removed':
      if (!actor) return meTargeted ? '你已不在本部门，已离开部门群' : `${list}已离开部门群`
      return `${actor}将${list}移出了群聊`
    case 'member_left':
      return `${actor}退出了群聊`
    case 'group_renamed':
      if (!actor) return `部门已改名，群名改为“${content.name ?? ''}”`
      return `${actor}将群名改为“${content.name ?? ''}”`
    case 'group_notice':
      return `${actor}修改了群公告`
    case 'group_mute_all':
      return content.mute_all ? `${actor}开启了全员禁言，只有群主和群管理员可以发言` : `${actor}关闭了全员禁言`
    case 'owner_transferred':
      return actor ? `${actor}将群主转让给${list}` : `原群主账号已停用，群主已转给${list}`
    case 'admins_added':
      return !actor ? `${list}成为部门管理员，已设为群管理员` : `${actor}将${list}设为群管理员`
    case 'admins_removed':
      return !actor ? `${list}不再是部门管理员，已取消群管理员` : `${actor}取消了${list}的群管理员`
    case 'group_dissolved':
      return actor ? `${actor}已解散该群` : '部门已删除，部门群已解散'
    default:
      return ''
  }
}

/** 撤回提示：本人“你撤回了一条消息”；群管理员撤回别人的带“（群管理员）”。 */
export function recallText(
  msg: Pick<StoredMessage, 'recalled' | 'sender_id' | 'sender_kind'>,
  ctx: SystemTextContext,
): string {
  const recalled = msg.recalled
  if (!recalled) return ''
  if (recalled.by_kind === 'app') return `${senderLabel({ sender_kind: 'app', sender_id: recalled.by }, ctx.nameOf)}撤回了一条消息`
  const actor = actorName(recalled.by, ctx)
  const samePerson = msg.sender_kind === 'user' && msg.sender_id === recalled.by
  if (samePerson) return `${actor}撤回了一条消息`
  const isAdmin = ctx.roleOf?.(recalled.by) === 'owner' || ctx.roleOf?.(recalled.by) === 'admin'
  // 应用、机器人的 ID 会和用户的重复，不能当成用户去查
  const target = msg.sender_kind === 'app' || msg.sender_kind === 'robot' ? senderLabel(msg, ctx.nameOf) : actorName(msg.sender_id, ctx)
  return isAdmin ? `${actor}（群管理员）撤回了${target}的一条消息` : `${actor}撤回了${target}的一条消息`
}

// ---- 权限（convs.md「角色与权限」「部门群」）----

export interface ConvCaps {
  isGroup: boolean
  /** 部门群：没有群主，成员由组织架构决定。 */
  isDeptGroup: boolean
  /** 本人还在会话里（active）。 */
  active: boolean
  isOwner: boolean
  /** 群主或群管理员。 */
  isAdmin: boolean
  canSend: boolean
  readonlyReason: string | undefined
  canMentionAll: boolean
  canRename: boolean
  canEditNotice: boolean
  canMuteAll: boolean
  canAddMembers: boolean
  canRemoveMembers: boolean
  canSetAdmins: boolean
  canTransferOwner: boolean
  canDissolve: boolean
  canLeave: boolean
  /** 随时撤回群里任何人的消息。 */
  canRecallAny: boolean
}

/** readonly_reason → 提示文字（convs.md 表，原型有的照原型）。 */
export function readonlyText(reason: string | undefined): string | undefined {
  switch (reason) {
    case 'app_notice':
      return '这是应用通知会话，不能直接回复。点卡片上的按钮即可处理。'
    case 'peer_disabled':
      return '对方账号已停用，不能再发消息'
    case 'left':
      return '你已退出该群聊'
    case 'removed':
      return '你已被移出该群聊'
    case 'dissolved':
      return '该群聊已解散'
    case 'conv_muted':
      return '全员禁言中，只有群主和群管理员可以发言'
    default:
      return undefined
  }
}

/** 本人还在这个会话里（convs.md：status 为 active 或没带；left / removed / dissolved 都算不在）。 */
export function isConvActive(conv: StoredConversation): boolean {
  return conv.status === undefined || conv.status === 'active'
}

/** 本人在这个会话里能做什么；界面据此显示或隐藏入口（服务端仍逐个接口校验）。 */
export function conversationCaps(conv: StoredConversation, meId: number): ConvCaps {
  const isGroup = conv.type === 'group'
  const isDeptGroup = isGroup && conv.dept_id !== undefined
  const active = isConvActive(conv)
  const isOwner = isGroup && conv.owner_id === meId
  const isAdmin = isOwner || (isGroup && conv.role === 'admin')
  const canManage = isGroup && active && isAdmin
  const reason = active ? conv.readonly_reason : statusReadonlyReason(conv.status)
  return {
    isGroup,
    isDeptGroup,
    active,
    isOwner,
    isAdmin,
    canSend: reason === undefined,
    readonlyReason: reason,
    canMentionAll: isGroup && active && isAdmin,
    canRename: canManage && !isDeptGroup,
    canEditNotice: canManage,
    canMuteAll: canManage,
    canAddMembers: isGroup && active && !isDeptGroup,
    canRemoveMembers: canManage && !isDeptGroup,
    canSetAdmins: canManage && !isDeptGroup && isOwner,
    canTransferOwner: canManage && !isDeptGroup && isOwner,
    canDissolve: canManage && !isDeptGroup && isOwner,
    canLeave: isGroup && active && !isDeptGroup && !isOwner,
    canRecallAny: isGroup && active && isAdmin,
  }
}

function statusReadonlyReason(status: string | undefined): string | undefined {
  if (status === 'left' || status === 'removed' || status === 'dissolved') return status
  return undefined
}

// ---- 正文切分（@ 高亮、网址链接）----

export type TextSegment =
  | { type: 'text'; text: string }
  | { type: 'mention'; text: string; userId?: number; all?: boolean; ai?: boolean }
  | { type: 'link'; text: string; href: string }

export interface MentionName {
  name: string
  userId?: number
  all?: boolean
  ai?: boolean
}

/** 群里 @ AI 助手时用的名字（AI 助手不是群成员）。 */
export const AI_NAME = 'AI 助手'

const URL_TAIL = '。，、；：！？）】》”’,.;:!?]'

/**
 * 把文字消息的正文切成片段：被 @ 的人姓名（以 mentions 为准，正文里的“@姓名”只是显示文字）
 * 高亮，http/https 网址可点击，其余按纯文本。
 */
export function splitText(text: string, mentions: MentionName[] = []): TextSegment[] {
  const tokens: Array<{ kind: 'mention' | 'link'; pattern: RegExp; mention?: MentionName }> = []
  // 姓名长的在前，避免“@王强”吃掉“@王强强”的前半段
  const named = [...mentions].filter((m) => !m.all && m.name).sort((a, b) => b.name.length - a.name.length)
  for (const m of named) tokens.push({ kind: 'mention', pattern: new RegExp(`@${escapeRegExp(m.name)}`), mention: m })
  if (mentions.some((m) => m.all)) tokens.push({ kind: 'mention', pattern: /@所有人/, mention: { name: '所有人', all: true } })
  tokens.push({ kind: 'link', pattern: /https?:\/\/[^\s<>"'`，。；！？、（）【】《》“”]+/ })

  const out: TextSegment[] = []
  let rest = text
  while (rest) {
    let best: { index: number; length: number; token: (typeof tokens)[number] } | undefined
    for (const token of tokens) {
      const match = token.pattern.exec(rest)
      if (match && (best === undefined || match.index < best.index)) {
        best = { index: match.index, length: match[0].length, token }
      }
    }
    if (!best) {
      out.push({ type: 'text', text: rest })
      break
    }
    if (best.index > 0) out.push({ type: 'text', text: rest.slice(0, best.index) })
    const matched = rest.slice(best.index, best.index + best.length)
    rest = rest.slice(best.index + best.length)
    if (best.token.kind === 'mention') {
      const m = best.token.mention!
      out.push({ type: 'mention', text: matched, userId: m.userId, all: m.all, ai: m.ai })
    } else {
      // 句末标点不算网址的一部分
      const url = trimUrl(matched, URL_TAIL)
      const tail = matched.slice(url.length)
      out.push({ type: 'link', text: url, href: url })
      if (tail) out.push({ type: 'text', text: tail })
    }
  }
  return out
}

function escapeRegExp(s: string): string {
  return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}

// ---- 已读（convs.md「GET /convs/{conv_id}/reads」的客户端计算）----

/** 对 seq 为 s 的一条消息：应读的人是 joined_seq < s 且不是发送者的成员；返回已读、未读的用户 ID（按成员表顺序）。 */
export function readStats(
  seq: number,
  senderId: number | undefined,
  members: ConvMemberRead[],
  order?: (userId: number) => number,
): { read: number[]; unread: number[] } {
  const read: number[] = []
  const unread: number[] = []
  for (const m of members) {
    if (m.user_id === senderId || m.joined_seq >= seq) continue
    ;(m.read_seq >= seq ? read : unread).push(m.user_id)
  }
  const sort = (list: number[]) => (order ? list.sort((a, b) => order(a) - order(b)) : list)
  return { read: sort(read), unread: sort(unread) }
}

// ---- 消息流行（日期分隔线 + 消息 + 系统提示）----

export type MessageRow =
  | { kind: 'date'; key: string; label: string; time: number }
  | { kind: 'system'; key: string; text: string; msg: StoredMessage; canReedit: boolean; originalText: string }
  | { kind: 'message'; key: string; msg: StoredMessage }

export interface BuildRowsContext extends SystemTextContext {
  now?: number
  /** 本人撤回的文字消息：从本机内存取原文，用于“重新编辑”。 */
  originalText?: (msgId: string) => string | undefined
}

/**
 * 把一个会话的消息（已按 (hlc, id) 排好）排成界面行：跨天处插入日期分隔线；
 * system 消息显示为居中提示行，其中 recall 事件不单独成行（原消息已在原位换成撤回提示）。
 */
export function buildMessageRows(messages: StoredMessage[], ctx: BuildRowsContext): MessageRow[] {
  const now = ctx.now ?? Date.now()
  const rows: MessageRow[] = []
  let lastDay = Number.NaN
  for (const msg of messages) {
    const time = messageTime(msg)
    const day = startOfDay(new Date(time))
    if (day !== lastDay) {
      rows.push({ kind: 'date', key: `d${day}`, label: dayLabel(time, now), time })
      lastDay = day
    }
    if (msg.kind === 'system') {
      const content = (msg.content ?? {}) as SystemContent
      if (content.event === 'recall') continue
      const text = systemMessageText(content, ctx)
      if (!text) continue
      rows.push({ kind: 'system', key: msg.id, text, msg, canReedit: false, originalText: '' })
      continue
    }
    if (msg.recalled) {
      const originalText = msg.kind === 'text' ? ctx.originalText?.(msg.id) : undefined
      const mine = msg.sender_kind === 'user' && msg.sender_id === ctx.meId && msg.recalled.by === ctx.meId
      rows.push({
        kind: 'system',
        key: msg.id,
        text: recallText(msg, ctx),
        msg,
        canReedit: mine && originalText !== undefined,
        originalText: originalText ?? '',
      })
      continue
    }
    rows.push({ kind: 'message', key: msg.id, msg })
  }
  return rows
}

/** 文字消息里的 @ 姓名：以 mentions 为准，姓名取不到的人不生成片段。 */
export function mentionNames(content: TextContent | undefined, nameOf: (id: number) => string | undefined): MentionName[] {
  const out: MentionName[] = []
  for (const id of content?.mentions ?? []) {
    const name = nameOf(id)
    if (name) out.push({ name, userId: id })
  }
  if (content?.mention_apps?.length) out.push({ name: AI_NAME, ai: true }) // V1 只能 @ AI 助手
  if (content?.mention_all) out.push({ name: '所有人', all: true })
  return out
}

/** 群里 AI 对本人提问的回答：和被 @ 一样提醒，开了免打扰也提醒（ai.md「群里 @AI 助手」）。 */
export function answersMe(msg: StoredMessage, conv: { type?: string } | undefined, me: number): boolean {
  return conv?.type === 'group' && msg.sender_kind === 'app' && msg.ai?.reply_to?.sender_id === me
}
