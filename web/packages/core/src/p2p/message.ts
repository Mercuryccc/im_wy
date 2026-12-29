/**
 * 降级消息的签名对象、接收校验和本地消息的互相转换（docs/api/offline.md「签名格式」，
 * docs/design/降级状态机.md §5–§6）。都是纯函数。
 */
import { MsgOriginP2P, OfflineSignedVersion, type OfflineFileDesc, type OfflineSignedMessage } from '@im/protocol'
import { plainName } from '../file-name'
import { compareHlc, encodeHlc, parseHlc } from '../hlc'
import { messageSummary } from '../present'
import type { StoredConversation, StoredMessage } from '../store-adapter'
import { isUuid7 } from '../uuid7'
import type { DirectIdentity } from './link'

/** 原始字节串最长 64 KB。 */
export const RAW_MAX_BYTES = 64 * 1024
/** 一条文字消息最多多少字（messages.md），AI 对话里的提问也一样。 */
export const TEXT_MAX = 5000

export function toBase64(bytes: Uint8Array): string {
  let bin = ''
  for (let i = 0; i < bytes.length; i += 0x8000) bin += String.fromCharCode(...bytes.subarray(i, i + 0x8000))
  return btoa(bin)
}

export function fromBase64(b64: string): Uint8Array<ArrayBuffer> {
  const bin = atob(b64)
  const out = new Uint8Array(bin.length)
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i)
  return out
}

/** 一个群成员在本地快照里的样子。 */
export interface DirectMember {
  id: number
  role: string
}

/** 判断一条消息收不收、发不发要知道的事。 */
export interface ConvContext {
  meId: number
  conv: StoredConversation | undefined
  /** 群成员名单；没有缓存过为 undefined。 */
  members?: DirectMember[]
  /** 本地可见的联系人，没有停用。 */
  isContact: (userId: number) => boolean
}

/** 签名对象编码成原始字节串；超过 64 KB 返回 undefined。 */
export function encodeRaw(msg: Omit<OfflineSignedMessage, 'v'>): string | undefined {
  const bytes = new TextEncoder().encode(JSON.stringify({ v: OfflineSignedVersion, ...msg }))
  return bytes.length > RAW_MAX_BYTES ? undefined : toBase64(bytes)
}

function isObject(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null && !Array.isArray(v)
}

function isId(v: unknown): v is number {
  return typeof v === 'number' && Number.isSafeInteger(v) && v > 0
}

/** 原文要存在本机：不用到的长度不收。 */
const CERT_SERIAL_MAX = 32
const MIME_MAX = 127

/** 签名对象每一层认得的键。 */
const TOP_KEYS = ['v', 'id', 'conv_id', 'sender_id', 'device_id', 'cert_serial', 'kind', 'content', 'hlc']
const CONTENT_KEYS: Record<string, string[]> = {
  text: ['text', 'mentions', 'mention_all', 'quote'],
  image: ['file', 'width', 'height', 'quote'],
  file: ['file', 'quote'],
}
const FILE_KEYS = ['name', 'size', 'mime', 'sha256']

/**
 * 同一份原文，服务端（Go）和这里（JS）必须读出一样的内容：Go 不分大小写、重复的键后一个算数，
 * 所以有多余的键、重复的键都不收；数字只收普通的整数写法（5e0 在 Go 里不是整数）。json 已经能被 JSON.parse 解析。
 */
function unambiguous(json: string, v: Record<string, unknown>): boolean {
  const only = (o: unknown, keys: string[]): boolean => !isObject(o) || Object.keys(o).every((k) => keys.includes(k))
  const c = v.content as Record<string, unknown>
  if (!only(v, TOP_KEYS) || !only(c, CONTENT_KEYS[v.kind as string] ?? []) || !only(c.file, FILE_KEYS) || !only(c.quote, ['msg_id', 'sender_id'])) return false
  // 重复的键解析后看不出来：逐个数原文里的键
  let keys = 0
  for (const [token, colon] of json.matchAll(/"(?:[^"\\]|\\.)*"(\s*:)?|-?\d[\d.eE+-]*/g)) {
    if (colon) keys += 1
    else if (token[0] !== '"' && !/^-?\d+$/.test(token)) return false
  }
  return keys === [v, c, c.file, c.quote].reduce<number>((n, o) => n + (isObject(o) ? Object.keys(o).length : 0), 0)
}

/** 解析原始字节串；不是合法的签名对象返回 undefined（bad_format）。 */
export function decodeRaw(raw: unknown): OfflineSignedMessage | undefined {
  if (typeof raw !== 'string' || raw.length > (RAW_MAX_BYTES / 3) * 4 + 4) return undefined
  let v: unknown
  let json: string
  try {
    const bytes = fromBase64(raw)
    if (bytes.length > RAW_MAX_BYTES) return undefined
    json = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(bytes)
    v = JSON.parse(json)
    // 垫了很多空白的不收：原文要存在本机。各端的写法可以稍有不同，留一倍的余量
    if (bytes.length > 2 * new TextEncoder().encode(JSON.stringify(v)).length) return undefined
  } catch {
    return undefined
  }
  if (!isObject(v) || v.v !== OfflineSignedVersion || typeof v.id !== 'string' || !isUuid7(v.id)) return undefined
  if (!isId(v.conv_id) || !isId(v.sender_id) || typeof v.device_id !== 'string' || typeof v.cert_serial !== 'string' || v.cert_serial.length > CERT_SERIAL_MAX) return undefined
  // hlc 是 63 位以内的十进制：本地库和服务端都按有符号 64 位存
  if (typeof v.hlc !== 'string' || !/^[1-9]\d{0,18}$/.test(v.hlc) || BigInt(v.hlc) > 0x7fff_ffff_ffff_ffffn) return undefined
  if (!isObject(v.content) || !contentShapeOk(v.kind, v.content) || !unambiguous(json, v)) return undefined
  return v as unknown as OfflineSignedMessage
}

function contentShapeOk(kind: unknown, c: Record<string, unknown>): boolean {
  if (c.quote !== undefined && !(isObject(c.quote) && typeof c.quote.msg_id === 'string' && isUuid7(c.quote.msg_id) && (c.quote.sender_id === undefined || isId(c.quote.sender_id)))) return false
  if (kind === 'text') {
    if (typeof c.text !== 'string' || c.text === '') return false
    if (c.mentions !== undefined && !(Array.isArray(c.mentions) && c.mentions.every(isId) && new Set(c.mentions).size === c.mentions.length)) return false
    return c.mention_all === undefined || typeof c.mention_all === 'boolean'
  }
  if (kind !== 'image' && kind !== 'file') return false
  if (kind === 'image' && !(isId(c.width) && isId(c.height))) return false
  return isFileDesc(c.file)
}

/** 文件名的规则和服务端的一样（files.md）。 */
function isFileDesc(f: unknown): f is OfflineFileDesc {
  return (
    isObject(f) &&
    typeof f.name === 'string' && f.name !== '' && f.name.length <= 255 && !/[\\/:*?"<>|\p{Cc}]/u.test(f.name) && plainName(f.name) === f.name &&
    typeof f.size === 'number' && Number.isSafeInteger(f.size) && f.size >= 0 &&
    typeof f.mime === 'string' && f.mime.length <= MIME_MAX &&
    typeof f.sha256 === 'string' && /^[0-9a-f]{64}$/.test(f.sha256)
  )
}

/**
 * 这个人能不能在这个会话里发这条内容（发送前自查和接收校验共用，§6 第 4–8 项）。
 * 可以返回 undefined，不行返回拒收的 code。
 */
export function sendProblem(senderId: number, kind: string, content: unknown, ctx: ConvContext): string | undefined {
  const { conv, meId, members } = ctx
  if (!conv || (conv.status !== undefined && conv.status !== 'active')) return 'conv_unknown'
  let role = 'member'
  if (conv.type === 'direct') {
    const peer = conv.peer_user?.id
    if (peer === undefined || !ctx.isContact(peer) || (senderId !== meId && senderId !== peer)) return 'not_contact'
  } else if (conv.type === 'self') {
    if (senderId !== meId) return 'not_contact'
  } else if (conv.type === 'group') {
    const sender = members?.find((m) => m.id === senderId)
    if (!sender || !members?.some((m) => m.id === meId)) return 'not_member'
    role = sender.role
  } else return 'conv_unknown'
  const manager = role === 'owner' || role === 'admin'
  if (conv.mute_all && !manager) return 'not_allowed'
  if (kind !== 'text') return undefined
  const c = content as { text: string; mentions?: number[]; mention_all?: boolean }
  if ([...c.text].length > TEXT_MAX || (c.mention_all && !manager)) return 'not_allowed'
  if (!c.mentions?.length) return undefined
  // 只有群聊能 @ 人，同服务端
  const ids = new Set(conv.type === 'group' ? members?.map((m) => m.id) : [])
  return c.mentions.every((id) => ids.has(id)) ? undefined : 'not_allowed'
}

/**
 * 签名里的身份要和这条连接的证书一致（§6 第 2 项）。不比证书序列号：续期沿用同一把密钥，续期前签的消息，
 * 原文里是旧序列号，用现在这张证书的公钥一样验得过；重签的话，消息时间早于新证书的生效时间，服务端不给存档。
 */
export function identityMatches(msg: OfflineSignedMessage, from: DirectIdentity): boolean {
  return msg.sender_id === from.user_id && msg.device_id === from.device_id
}

/** 显示用的 HLC：对方写的时间比本机现在晚时按本机现在算，不让一条消息一直压在最下面。 */
export function displayHlc(hlc: string, now: number): string {
  const limit = { millis: now, counter: 0xffff, node: '' }
  return compareHlc(parseHlc(hlc), limit) > 0 ? encodeHlc(limit) : hlc
}

/** 转成本地消息；quoted 是本地有的被引用的消息，用来显示摘要。 */
export function toStored(
  msg: OfflineSignedMessage,
  envelope: { raw: string; sig: string },
  opts: { now: number; received?: boolean; quoted?: StoredMessage },
): StoredMessage {
  const hlc = opts.received ? displayHlc(msg.hlc, opts.now) : msg.hlc
  return {
    conv_id: msg.conv_id,
    id: msg.id,
    sender_kind: 'user',
    sender_id: msg.sender_id,
    kind: msg.kind,
    content: localContent(msg, opts.quoted),
    hlc,
    created_at: new Date(parseHlc(hlc).millis).toISOString(),
    origin: MsgOriginP2P,
    p2p: { state: 'pending', ...envelope, ...(opts.received ? { received_at: new Date(opts.now).toISOString() } : {}) },
  }
}

/** 文件还没有服务端的 ID：file.id 为 0，多留一个 sha256。 */
export function localContent(msg: OfflineSignedMessage, quoted: StoredMessage | undefined): unknown {
  const c = { ...(msg.content as Record<string, unknown>) }
  if (msg.kind !== 'text') c.file = { id: 0, ...(c.file as OfflineFileDesc) }
  const quote = c.quote as { msg_id: string; sender_id?: number } | undefined
  if (!quote) return c
  if (quoted && (quote.sender_id ?? quoted.sender_id) === quoted.sender_id) {
    c.quote = { msg_id: quoted.id, seq: quoted.seq, sender_kind: quoted.sender_kind, sender_id: quoted.sender_id, kind: quoted.kind, summary: messageSummary(quoted) }
  } else delete c.quote // 找不到被引用的消息，或者不是那个人发的：同服务端的做法，不显示引用（raw 里还在）
  return c
}

/** 要签名的内容：引用只留 msg_id 和发送者，文件换成降级文件描述；这种消息不能直连发时返回 undefined。 */
export function signedContent(kind: string, content: unknown): Record<string, unknown> | undefined {
  if (!isObject(content)) return undefined
  const c: Record<string, unknown> = {}
  if (isObject(content.quote)) c.quote = { msg_id: content.quote.msg_id, ...(isId(content.quote.sender_id) ? { sender_id: content.quote.sender_id } : {}) }
  if (kind === 'text') {
    c.text = content.text
    if (Array.isArray(content.mentions) && content.mentions.length) c.mentions = [...new Set(content.mentions)]
    if (content.mention_all) c.mention_all = true
  } else {
    const f = content.file as (OfflineFileDesc & { id?: number }) | undefined
    if (!f) return undefined
    c.file = { name: f.name, size: f.size, mime: f.mime, sha256: f.sha256 }
    if (kind === 'image') Object.assign(c, { width: content.width, height: content.height })
  }
  return contentShapeOk(kind, c) ? c : undefined
}
