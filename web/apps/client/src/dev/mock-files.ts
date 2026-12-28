/**
 * 假后端的文件部分（只在 `VITE_IM_MOCK=1` 的开发构建里用）：照 docs/api/http/files.md 模拟
 * 上传策略、创建上传（内容已有时走秒传挑战）、分块、完成、取消，以及缩略图、原图和下载票据；
 * 照 docs/api/http/stickers.md 模拟收藏表情（列表、添加、删除、排序，改完推 stickers_changed）。
 *
 * 简化：不校验分块和整文件的 SHA-256、不限流、上传会话不过期；缩略图直接给原图；
 * 下载地址是本页的 blob: 地址（浏览器 `<a download>` 直接存盘，不经假后端的 fetch）。
 */
import {
  StickerMaxBytes,
  StickerMaxCount,
  type FileDownloadTicketResponse,
  type FileInfo,
  type FilePolicyResponse,
  type Sticker,
  type UploadCreateRequest,
  type UploadSession,
} from '@im/protocol'
import type { MockUser } from './mock-data'

const CHUNK_SIZE = 8 * 1024 * 1024
const POLICY: FilePolicyResponse = { max_file_size: 4 * 1024 * 1024 * 1024, type_rule: 'blacklist', extensions: ['exe', 'bat', 'cmd'], chunk_size: CHUNK_SIZE, upload_parallel: 3 }

const MIME: Record<string, string> = {
  jpg: 'image/jpeg',
  jpeg: 'image/jpeg',
  png: 'image/png',
  gif: 'image/gif',
  webp: 'image/webp',
  bmp: 'image/bmp',
  pdf: 'application/pdf',
  txt: 'text/plain',
  zip: 'application/zip',
  docx: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
  xlsx: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
  pptx: 'application/vnd.openxmlformats-officedocument.presentationml.presentation',
}

interface MockUpload {
  req: UploadCreateRequest
  uploaderId: number
  status: 'challenge' | 'uploading' | 'completed'
  chunks: Array<Uint8Array | undefined>
  createdAt: string
  file?: FileInfo
}

const uploads = /*#__PURE__*/ new Map<string, MockUpload>()
/** 已入库的内容：sha256 → 字节。 */
const blobs = /*#__PURE__*/ new Map<string, Blob>()
const files = /*#__PURE__*/ new Map<number, FileInfo>()
let uploadSeq = 0
let fileSeq = 300000

function json(data: unknown, status = 200): Response {
  return new Response(JSON.stringify(data), { status, headers: { 'Content-Type': 'application/json' } })
}

function fail(status: number, code: string, msg: string, details?: Record<string, unknown>): Response {
  return json({ err: { code, msg, details } }, status)
}

function extOf(name: string): string {
  const dot = name.lastIndexOf('.')
  return dot > 0 ? name.slice(dot + 1).toLowerCase() : ''
}

function bitmap(bits: boolean[]): string {
  const bytes = new Uint8Array(Math.ceil(bits.length / 8))
  bits.forEach((on, i) => {
    if (on) bytes[i >> 3]! |= 0x80 >> (i & 7)
  })
  return btoa(String.fromCharCode(...bytes))
}

function view(id: string, u: MockUpload): UploadSession {
  const count = Math.max(1, Math.ceil(u.req.size / CHUNK_SIZE))
  const bits = Array.from({ length: count }, (_, i) => !!u.chunks[i])
  return {
    upload_id: id,
    status: u.status,
    name: u.req.name,
    size: u.req.size,
    sha256: u.req.sha256,
    purpose: u.req.purpose,
    conv_id: u.req.conv_id,
    chunk_size: CHUNK_SIZE,
    chunk_count: count,
    received: bitmap(bits),
    received_count: bits.filter(Boolean).length,
    parallel: POLICY.upload_parallel,
    challenge: u.status === 'challenge' ? { offset: 0, length: Math.min(u.req.size, 4096), nonce: 'bW9jaw==' } : undefined,
    file: u.file,
    created_at: u.createdAt,
    expires_at: new Date(Date.now() + 24 * 3600_000).toISOString(),
  }
}

/** 内容入库后新建一条文件记录（同一内容每发一次就是一条新记录，files.md）。 */
function newFile(u: MockUpload): FileInfo {
  const mime = MIME[extOf(u.req.name)] ?? 'application/octet-stream'
  const image = mime.startsWith('image/')
  const file: FileInfo = {
    id: ++fileSeq,
    name: u.req.name,
    size: u.req.size,
    mime,
    sha256: u.req.sha256,
    purpose: u.req.purpose,
    conv_id: u.req.conv_id,
    uploader_kind: 'user',
    uploader_id: u.uploaderId,
    created_at: new Date().toISOString(),
    thumb_status: image ? 'ready' : 'none',
    preview: image ? { kind: 'image', status: 'ready' } : { kind: 'none', status: 'unavailable', reason: 'unsupported_type' },
  }
  files.set(file.id, file)
  return file
}

/** msg.send 时按文件 ID 补齐名称、大小、类型（服务端忽略客户端填的这几项，messages.md）。 */
export function fillFileContent(kind: string, content: unknown): unknown {
  if (kind !== 'image' && kind !== 'file' && kind !== 'sticker') return content
  const c = content as { file?: { id?: number } }
  const file = c.file?.id ? files.get(c.file.id) : undefined
  if (!file) return content
  return { ...c, file: { id: file.id, name: file.name, size: file.size, mime: file.mime } }
}

/** 文件接口；不是文件接口返回 undefined，交回给假后端的其他部分。 */
export async function handleFileRequest(path: string, method: string, init: RequestInit | undefined, me: MockUser): Promise<Response | undefined> {
  if (!path.startsWith('/api/v1/files')) return undefined
  if (path === '/api/v1/files/policy') return json(POLICY)

  if (path === '/api/v1/files/uploads' && method === 'POST') {
    const req = JSON.parse(String(init?.body)) as UploadCreateRequest
    if (req.size > POLICY.max_file_size) return fail(413, 'file_too_large', '文件超过大小上限', { max_size: POLICY.max_file_size })
    if (req.purpose === 'sticker') {
      if (!/^image\/(gif|png|jpeg|webp)$/.test(MIME[extOf(req.name)] ?? '')) return fail(400, 'file_type_not_allowed', '表情只能是图片', { ext: extOf(req.name), type_rule: 'whitelist' })
      if (req.size > StickerMaxBytes) return fail(413, 'file_too_large', '表情图片超过上限', { max_size: StickerMaxBytes })
    }
    if (POLICY.extensions.includes(extOf(req.name))) return fail(400, 'file_type_not_allowed', '管理员不允许发送这类文件', { ext: extOf(req.name) })
    const id = `up_mock_${++uploadSeq}`
    const u: MockUpload = { req, uploaderId: me.id, status: blobs.has(req.sha256) ? 'challenge' : 'uploading', chunks: [], createdAt: new Date().toISOString() }
    uploads.set(id, u)
    return json(view(id, u), 201)
  }

  const up = /^\/api\/v1\/files\/uploads\/([^/]+)(?:\/(proof|complete|chunks\/(\d+)))?$/.exec(path)
  if (up) {
    const id = decodeURIComponent(up[1]!)
    const u = uploads.get(id)
    if (!u) return fail(404, 'not_found', '上传会话不存在或已过期')
    if (!up[2] && method === 'GET') return json(view(id, u))
    if (!up[2] && method === 'DELETE') {
      uploads.delete(id)
      return new Response(null, { status: 204 })
    }
    if (up[2] === 'proof' && method === 'POST') {
      // 假后端不核对挑战答案，内容已有就直接秒传
      u.status = 'completed'
      u.file = newFile(u)
      return json(view(id, u))
    }
    if (up[3] !== undefined && method === 'PUT') {
      const body = init?.body
      const bytes = body instanceof ArrayBuffer ? new Uint8Array(body) : body instanceof Uint8Array ? body : new Uint8Array(await new Response(body as BodyInit).arrayBuffer())
      u.chunks[Number(up[3])] = bytes
      const v = view(id, u)
      return json({ index: Number(up[3]), received_count: v.received_count, chunk_count: v.chunk_count })
    }
    if (up[2] === 'complete' && method === 'POST') {
      if (u.status === 'completed') return json(view(id, u))
      const v = view(id, u)
      if (v.received_count < v.chunk_count) return fail(409, 'upload_incomplete', '还有分块没有上传', { missing_count: v.chunk_count - v.received_count })
      blobs.set(u.req.sha256, new Blob(u.chunks as BlobPart[], { type: MIME[extOf(u.req.name)] ?? 'application/octet-stream' }))
      u.chunks = []
      u.status = 'completed'
      u.file = newFile(u)
      return json(view(id, u))
    }
    return undefined
  }

  const one = /^\/api\/v1\/files\/(\d+)(?:\/(download-ticket|download|thumbnail|preview\/content))?$/.exec(path)
  if (one) {
    const file = files.get(Number(one[1]))
    if (!file) return fail(404, 'not_found', '文件不存在或没有权限')
    const blob = blobs.get(file.sha256)
    if (!blob) return fail(410, 'file_gone', '文件已过保留期')
    if (!one[2] && method === 'GET') return json(file)
    if (one[2] === 'download-ticket' && method === 'POST') {
      const res: FileDownloadTicketResponse = { ticket: `dt_mock_${file.id}`, url: URL.createObjectURL(blob), expires_at: new Date(Date.now() + 300_000).toISOString() }
      return json(res)
    }
    if (one[2] === 'download') {
      const h = new Headers(init?.headers)
      const range = /^bytes=(\d+)-(\d+)$/.exec(h.get('Range') ?? '')
      if (!range || (h.get('If-Range') ?? `"${file.sha256}"`) !== `"${file.sha256}"`) return new Response(blob)
      return new Response(blob.slice(Number(range[1]), Number(range[2]) + 1), { status: 206, headers: { 'Content-Range': `bytes ${range[1]}-${range[2]}/${blob.size}` } })
    }
    if (one[2] === 'thumbnail' || one[2] === 'preview/content') {
      if (!file.mime.startsWith('image/')) return fail(409, 'preview_unavailable', '这类文件没有缩略图')
      return new Response(blob, { headers: { 'Content-Type': file.mime } })
    }
  }
  return undefined
}

// ---- 收藏表情（stickers.md） ----

const stickerLists = /*#__PURE__*/ new Map<number, Sticker[]>()
let stickerSeq = 500

async function imageSize(blob: Blob): Promise<{ width: number; height: number } | undefined> {
  try {
    const bmp = await createImageBitmap(blob)
    const size = { width: bmp.width, height: bmp.height }
    bmp.close()
    return size
  } catch {
    return undefined
  }
}

/** 收藏表情接口；不是收藏表情接口返回 undefined。changed 在列表变化后调用（推 stickers_changed）。 */
export async function handleStickerRequest(path: string, method: string, init: RequestInit | undefined, me: MockUser, changed: () => void): Promise<Response | undefined> {
  if (!path.startsWith('/api/v1/stickers')) return undefined
  const list = stickerLists.get(me.id) ?? []
  stickerLists.set(me.id, list)
  const body = typeof init?.body === 'string' ? (JSON.parse(init.body) as Record<string, unknown>) : {}

  if (path === '/api/v1/stickers' && method === 'GET') return json({ items: list })
  if (path === '/api/v1/stickers' && method === 'POST') {
    const fileId = Number(body.file_id ?? 0)
    if (!fileId) return fail(400, 'invalid_request', '缺少 file_id', { fields: { file_id: 'required' } })
    const file = files.get(fileId)
    const blob = file ? blobs.get(file.sha256) : undefined
    if (!file || !blob) return fail(404, 'not_found', '文件不存在或没有权限')
    if (!/^image\/(gif|png|jpeg|webp)$/.test(file.mime)) return fail(400, 'invalid_request', '不是支持的图片格式', { fields: { file_id: 'not_image' } })
    if (file.size > StickerMaxBytes) return fail(413, 'file_too_large', '表情图片超过上限', { max_size: StickerMaxBytes })
    const same = list.find((s) => files.get(s.file.id)?.sha256 === file.sha256)
    if (same) return json(same)
    if (list.length >= StickerMaxCount) return fail(409, 'sticker_full', '收藏的表情已达上限', { max_count: StickerMaxCount })
    const size = await imageSize(blob)
    if (!size) return fail(400, 'invalid_request', '读不出图片', { fields: { file_id: 'not_image' } })
    // 从消息添加：为本人新建一条 sticker 文件记录；本人上传的 sticker 文件直接用
    let own = file
    if (file.purpose !== 'sticker' || file.uploader_id !== me.id) {
      own = { ...file, id: ++fileSeq, purpose: 'sticker', conv_id: undefined, uploader_id: me.id, created_at: new Date().toISOString() }
      files.set(own.id, own)
    }
    const sticker: Sticker = { id: ++stickerSeq, file: { id: own.id, name: own.name, size: own.size, mime: own.mime }, width: size.width, height: size.height, created_at: new Date().toISOString() }
    list.unshift(sticker)
    changed()
    return json(sticker, 201)
  }
  if (path === '/api/v1/stickers/order' && method === 'PUT') {
    const ids = Array.isArray(body.ids) ? (body.ids as number[]) : []
    const current = list.map((s) => s.id)
    if (ids.length !== current.length || new Set(ids).size !== ids.length || !ids.every((id) => current.includes(id))) {
      return fail(400, 'invalid_request', '列表与当前收藏不一致', { fields: { ids: 'mismatch' }, expected: current })
    }
    const byId = new Map(list.map((s) => [s.id, s]))
    list.splice(0, list.length, ...ids.map((id) => byId.get(id)!))
    changed()
    return new Response(null, { status: 204 })
  }
  const del = /^\/api\/v1\/stickers\/(\d+)$/.exec(path)
  if (del && method === 'DELETE') {
    const i = list.findIndex((s) => s.id === Number(del[1]))
    if (i >= 0) {
      list.splice(i, 1)
      changed()
    }
    return new Response(null, { status: 204 })
  }
  return undefined
}
