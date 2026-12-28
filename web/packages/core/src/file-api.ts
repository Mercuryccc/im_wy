/**
 * 文件接口（docs/api/http/files.md）与收藏表情接口（docs/api/http/stickers.md）。
 *
 * - 分块上传的请求体是原始字节，请求头带 X-Chunk-SHA256（不是 JSON，也不做 Base64）；
 * - 下载、缩略图、预览内容返回文件字节：浏览器端缩略图和原图用 fetch 带 Authorization 取回再转成 blob 地址，
 *   大文件下载先申请一次性票据，交给浏览器原生下载（不把文件读进内存）。
 */
import {
  UploadChunkSHA256Header,
  type FileDownloadTicketResponse,
  type FileInfo,
  type FilePolicyResponse,
  type FilePreview,
  type Sticker,
  type StickerListResponse,
  type UploadChunkResponse,
  type UploadCreateRequest,
  type UploadSession,
} from '@im/protocol'
import type { BytesPart, RestClient } from './rest'

export class FileApi {
  private readonly rest: RestClient

  constructor(rest: RestClient) {
    this.rest = rest
  }

  /** 文件策略：单文件上限、类型黑 / 白名单、分块参数。 */
  policy(): Promise<FilePolicyResponse> {
    return this.rest.get('/files/policy')
  }

  /** 创建上传；同一个人相同内容、用途和目标还有未完成的会话时取回原会话。 */
  createUpload(req: UploadCreateRequest): Promise<UploadSession> {
    return this.rest.post('/files/uploads', req)
  }

  /** 续传查询：取回已收到的块位图。 */
  getUpload(uploadId: string): Promise<UploadSession> {
    return this.rest.get(`/files/uploads/${encodeURIComponent(uploadId)}`)
  }

  /** 秒传应答：SHA-256(nonce ‖ 区间字节)。 */
  proof(uploadId: string, sha256: string): Promise<UploadSession> {
    return this.rest.post(`/files/uploads/${encodeURIComponent(uploadId)}/proof`, { sha256 })
  }

  /** 上传一个分块（原始字节）。 */
  putChunk(uploadId: string, index: number, body: ArrayBuffer, sha256: string, signal?: AbortSignal): Promise<UploadChunkResponse> {
    return this.rest.request('PUT', `/files/uploads/${encodeURIComponent(uploadId)}/chunks/${index}`, {
      body,
      headers: { 'Content-Type': 'application/octet-stream', [UploadChunkSHA256Header]: sha256 },
      signal,
    })
  }

  /** 完成上传：服务端整文件校验后入库，4 GB 约 5–10 秒；重复调用返回同一结果。 */
  complete(uploadId: string, signal?: AbortSignal): Promise<UploadSession> {
    return this.rest.post(`/files/uploads/${encodeURIComponent(uploadId)}/complete`, undefined, { signal })
  }

  /** 取消上传，删除会话和已收到的块；不存在也返回成功。 */
  cancelUpload(uploadId: string): Promise<void> {
    return this.rest.delete(`/files/uploads/${encodeURIComponent(uploadId)}`)
  }

  info(fileId: number): Promise<FileInfo> {
    return this.rest.get(`/files/${fileId}`)
  }

  /** 一次性下载票据（5 分钟有效、用一次就作废），url 是相对地址。 */
  downloadTicket(fileId: number): Promise<FileDownloadTicketResponse> {
    return this.rest.post(`/files/${fileId}/download-ticket`)
  }

  /** 文件的一段 [begin, end)，用来断点续传（桌面端）；内容已经不是 sha256 那一份时返回 undefined。ETag 是带引号的 SHA-256。 */
  downloadPart(fileId: number, begin: number, end: number, sha256: string, signal?: AbortSignal): Promise<ArrayBuffer | undefined> {
    return this.rest.part(`/files/${fileId}/download`, begin, end, `"${sha256}"`, signal)
  }

  /** 图片缩略图（最长边 400 像素）。还在生成时抛 preview_not_ready。 */
  thumbnail(fileId: number): Promise<Blob> {
    return this.rest.blob(`/files/${fileId}/thumbnail`)
  }

  /** 预览状态。 */
  preview(fileId: number): Promise<FilePreview> {
    return this.rest.get(`/files/${fileId}/preview`)
  }

  /** 预览内容：图片原图、PDF、转换后的 PDF、文本前 1 MB。 */
  previewContent(fileId: number): Promise<Blob> {
    return this.rest.blob(`/files/${fileId}/preview/content`)
  }

  /** 预览内容的一段 [begin, end)：PDF 边看边取。 */
  previewRange(fileId: number, begin: number, end: number, signal?: AbortSignal): Promise<BytesPart> {
    return this.rest.range(`/files/${fileId}/preview/content`, begin, end, signal)
  }

  // ---- 收藏表情（stickers.md） ----

  stickers(): Promise<StickerListResponse> {
    return this.rest.get('/stickers')
  }

  /** 加进收藏：本机上传的 sticker 文件，或收到的表情 / 图片消息里的文件。内容相同的已在列表里时返回已有的。 */
  addSticker(fileId: number): Promise<Sticker> {
    return this.rest.post('/stickers', { file_id: fileId })
  }

  deleteSticker(stickerId: number): Promise<void> {
    return this.rest.delete(`/stickers/${stickerId}`)
  }

  /** 整体调整顺序：ids 必须恰好是当前全部。 */
  orderStickers(ids: number[]): Promise<void> {
    return this.rest.put('/stickers/order', { ids })
  }
}
