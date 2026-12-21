/**
 * 假后端的文件部分（只在 `VITE_IM_MOCK=1` 的开发构建里用）：照 docs/api/http/files.md 模拟
 * 上传策略、创建上传（内容已有时走秒传挑战）、分块、完成、取消，以及缩略图、原图和下载票据。
 *
 * 简化：不校验分块和整文件的 SHA-256、不限流、上传会话不过期；缩略图直接给原图；
 * 下载地址是本页的 blob: 地址（浏览器 `<a download>` 直接存盘，不经假后端的 fetch）。
 */
import type { FileDownloadTicketResponse, FileInfo, FilePolicyResponse, UploadCreateRequest, UploadSession } from '@im/protocol'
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

  const one = /^\/api\/v1\/files\/(\d+)(?:\/(download-ticket|thumbnail|preview\/content))?$/.exec(path)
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
    if (one[2] === 'thumbnail' || one[2] === 'preview/content') {
      if (!file.mime.startsWith('image/')) return fail(409, 'preview_unavailable', '这类文件没有缩略图')
      return new Response(blob, { headers: { 'Content-Type': file.mime } })
    }
  }
  return undefined
}
