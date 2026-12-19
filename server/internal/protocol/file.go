package protocol

import "time"

// 文件上传、下载、缩略图和预览的结构，含义、权限和示例见 docs/api/http/files.md。
// 分块上传的请求体和下载、缩略图、预览内容的响应体都是二进制，不是 JSON，没有对应的结构；
// 分块的 SHA-256 放在请求头 UploadChunkSHA256Header 里。

// 文件用途（UploadCreateRequest.Purpose、FileInfo.Purpose），决定文件绑定到哪里、谁能访问、按什么规则删除。
// 文件保留期只清理 chat 和 open 的文件。
const (
	FilePurposeChat    = "chat"    // 聊天文件，创建上传时带 conv_id
	FilePurposeSpace   = "space"   // 文件库文件，创建上传时带 space_id 和目录；完成后用文件库接口登记，同名文件成为新版本
	FilePurposeNotice  = "notice"  // 公告附件，存进草稿或发布公告时绑定
	FilePurposeSticker = "sticker" // 收藏的表情图片，只接受图片；完成后用收藏表情接口添加，见 docs/api/http/stickers.md
	FilePurposeAvatar  = "avatar"  // 头像，由上传头像的接口在服务端建立；/api/v1/files 的接口不接受，也不能经它访问
	FilePurposeOpen    = "open"    // 应用经开放接口上传，发消息时再绑定会话；/api/v1 的接口不接受
)

// 上传会话状态（UploadSession.Status）。
const (
	UploadStatusChallenge = "challenge" // 服务器已有相同内容，等待秒传应答
	UploadStatusUploading = "uploading" // 分块上传中
	UploadStatusCompleted = "completed" // 已完成，UploadSession.File 是文件信息
)

// 文件类型限制方式（FilePolicyResponse.TypeRule），由管理员二选一。
const (
	FileTypeRuleBlacklist = "blacklist" // 只禁止列出的扩展名；列表为空表示不限制
	FileTypeRuleWhitelist = "whitelist" // 只允许列出的扩展名
)

// 缩略图状态（FileInfo.ThumbStatus）。
const (
	FileThumbNone    = "none"    // 不是图片，没有缩略图
	FileThumbPending = "pending" // 生成中
	FileThumbReady   = "ready"   // 可以获取
	FileThumbFailed  = "failed"  // 生成失败，例如图片无法解码
)

// 预览方式（FilePreview.Kind），按扩展名决定。
const (
	FilePreviewKindImage  = "image"  // 图片：JPG、PNG、GIF、WebP、BMP，显示原图
	FilePreviewKindPDF    = "pdf"    // PDF：客户端用 PDF.js 显示原文件
	FilePreviewKindOffice = "office" // Word、Excel、PowerPoint、WPS：服务端转换成 PDF 后显示
	FilePreviewKindText   = "text"   // 文本与代码：显示前 1 MB
	FilePreviewKindNone   = "none"   // 不支持在线预览，只能下载
)

// 预览状态（FilePreview.Status）。
const (
	FilePreviewStatusReady       = "ready"       // 可以获取预览内容
	FilePreviewStatusQueued      = "queued"      // Office 文件排队等待转换
	FilePreviewStatusConverting  = "converting"  // Office 文件转换中
	FilePreviewStatusFailed      = "failed"      // 转换失败，提示下载查看
	FilePreviewStatusUnsupported = "unsupported" // 不支持预览，提示下载查看
)

// 预览或缩略图不可用的原因（FilePreview.Reason，错误 preview_unavailable 的 details.reason）。
const (
	FilePreviewReasonUnsafeType      = "unsafe_type"      // HTML、SVG 等可执行内容，只能下载
	FilePreviewReasonTypeUnsupported = "type_unsupported" // 视频、音频、压缩包等，只能下载
	FilePreviewReasonTooLarge        = "too_large"        // Office 文件超过 100 MB，不转换
	FilePreviewReasonConvertFailed   = "convert_failed"   // 转换或缩略图生成出错
	FilePreviewReasonConvertTimeout  = "convert_timeout"  // 转换超过 120 秒
)

// 文件不可再访问的原因（错误 file_gone 的 details.reason）。
const (
	FileGoneRecalled = "recalled" // 所在消息已撤回
	FileGoneExpired  = "expired"  // 已过保留期
)

// UploadChunkSHA256Header 是分块上传时携带本块 SHA-256（64 位小写十六进制）的请求头。
const UploadChunkSHA256Header = "X-Chunk-SHA256"

// 文件模块的错误码，HTTP 状态和客户端处理见 docs/api/http/files.md。
// 跨模块的 file_too_large、file_type_not_allowed、not_member、space_readonly、space_quota_exceeded 在 codes.go。
const (
	CodeFileUploadExpired         = "upload_expired"          // 410 上传会话已过期
	CodeFileUploadProofFailed     = "upload_proof_failed"     // 400 秒传应答不对，会话已转为分块上传
	CodeFileChunkHashMismatch     = "chunk_hash_mismatch"     // 400 分块内容与 X-Chunk-SHA256 不符，重传这一块
	CodeFileUploadIncomplete      = "upload_incomplete"       // 409 还有分块没收到
	CodeFileHashMismatch          = "file_hash_mismatch"      // 422 整文件 SHA-256 与声明值不符，会话已删除
	CodeFileGone                  = "file_gone"               // 410 所在消息已撤回或文件已过保留期
	CodeFileDownloadTicketInvalid = "download_ticket_invalid" // 403 下载票据无效、过期、已用过或不是这个文件的
	CodeFileRangeNotSatisfiable   = "range_not_satisfiable"   // 416 Range 超出文件大小
	CodeFilePreviewNotReady       = "preview_not_ready"       // 409 缩略图或预览还在生成
	CodeFilePreviewUnavailable    = "preview_unavailable"     // 409 不支持预览或生成失败，只能下载
)

// FileTooLargeDetails 是 file_too_large 的 details。
type FileTooLargeDetails struct {
	// MaxSize 是上限，字节：聊天和文件库是单文件上限，收藏表情（purpose 为 sticker）是表情图片的上限。
	MaxSize int64 `json:"max_size"`
}

// FileTypeNotAllowedDetails 是 file_type_not_allowed 的 details。
type FileTypeNotAllowedDetails struct {
	// Ext 是被拒绝的扩展名，小写、不带点；没有扩展名时为空字符串。
	Ext string `json:"ext"`
	// TypeRule 是生效的限制方式：blacklist 或 whitelist；收藏表情只收图片，按 whitelist 返回。
	TypeRule string `json:"type_rule"`
}

// FileUploadIncompleteDetails 是 upload_incomplete 的 details。
type FileUploadIncompleteDetails struct {
	// MissingCount 是还没收到的分块数。
	MissingCount int `json:"missing_count"`
}

// FileReasonDetails 是 file_gone、preview_unavailable 的 details。
type FileReasonDetails struct {
	// Reason 是原因：file_gone 时见 FileGone 开头的常量，preview_unavailable 时见 FilePreviewReason 开头的常量。
	Reason string `json:"reason"`
}

// FilePreviewNotReadyDetails 是 preview_not_ready 的 details。
type FilePreviewNotReadyDetails struct {
	// Status 是当前状态：缩略图为 pending；Office 预览为 queued 或 converting。
	Status string `json:"status"`
}

// FileRangeDetails 是 range_not_satisfiable 的 details。
type FileRangeDetails struct {
	// Size 是文件总大小，字节。
	Size int64 `json:"size"`
}

// FilePolicyResponse 是 GET /api/v1/files/policy 的响应：客户端上传前预检用的文件策略。
type FilePolicyResponse struct {
	// MaxFileSize 是单文件大小上限，字节；聊天和文件库共用，默认 4 GB。
	MaxFileSize int64 `json:"max_file_size"`
	// TypeRule 是类型限制方式：blacklist 或 whitelist。
	TypeRule string `json:"type_rule"`
	// Extensions 是名单里的扩展名，小写、不带点；黑名单为空表示不限制。
	Extensions []string `json:"extensions"`
	// ChunkSize 是分块大小，字节，当前为 8388608（8 MB）。
	ChunkSize int64 `json:"chunk_size"`
	// UploadParallel 是建议的并发上传块数，当前为 3。
	UploadParallel int `json:"upload_parallel"`
}

// UploadCreateRequest 是 POST /api/v1/files/uploads 的请求：创建上传。
type UploadCreateRequest struct {
	// Name 是文件名，含扩展名，1–255 个字符。
	Name string `json:"name"`
	// Size 是文件字节数，至少 1。
	Size int64 `json:"size"`
	// SHA256 是整个文件的 SHA-256，64 位小写十六进制。
	SHA256 string `json:"sha256"`
	// Purpose 是用途：chat、space、notice 或 sticker。
	Purpose string `json:"purpose"`
	// ConvID 是会话 ID，purpose 为 chat 时必填。
	ConvID int64 `json:"conv_id,omitempty"`
	// SpaceID 是空间 ID，purpose 为 space 时必填。
	SpaceID int64 `json:"space_id,omitempty"`
	// ParentID 是 purpose 为 space 时的目标目录（目录项 ID）；为空表示空间根目录。
	ParentID *int64 `json:"parent_id,omitempty"`
}

// UploadChallenge 是秒传挑战：应答值 = SHA-256(nonce 字节 ‖ 文件的 [offset, offset+length) 字节)。
type UploadChallenge struct {
	// Offset 是区间起点，字节。
	Offset int64 `json:"offset"`
	// Length 是区间长度，字节，为 min(文件大小, 1 MB)。
	Length int64 `json:"length"`
	// Nonce 是服务端给的随机数，标准 Base64；计算时用解码后的字节。
	Nonce string `json:"nonce"`
}

// UploadSession 是上传会话。创建上传、续传查询、秒传应答、完成上传都返回它。
type UploadSession struct {
	// UploadID 是上传会话 ID，up_ 开头的不透明字符串。
	UploadID string `json:"upload_id"`
	// Status 是会话状态：challenge、uploading、completed。
	Status string `json:"status"`
	// Name 是文件名。
	Name string `json:"name"`
	// Size 是文件字节数。
	Size int64 `json:"size"`
	// SHA256 是创建时声明的整文件 SHA-256。
	SHA256 string `json:"sha256"`
	// Purpose 是用途。
	Purpose string `json:"purpose"`
	// ConvID 是会话 ID，purpose 为 chat 时出现。
	ConvID int64 `json:"conv_id,omitempty"`
	// SpaceID 是空间 ID，purpose 为 space 时出现。
	SpaceID int64 `json:"space_id,omitempty"`
	// ParentID 是 purpose 为 space 时的目标目录；为空表示根目录。
	ParentID *int64 `json:"parent_id,omitempty"`
	// ChunkSize 是分块大小，字节。
	ChunkSize int64 `json:"chunk_size"`
	// ChunkCount 是总块数。
	ChunkCount int `json:"chunk_count"`
	// Received 是已收到的块位图，标准 Base64；第 i 块对应第 i/8 个字节从高位数起的第 i%8 位。
	Received string `json:"received"`
	// ReceivedCount 是已收到的块数。
	ReceivedCount int `json:"received_count"`
	// Parallel 是建议的并发块数。
	Parallel int `json:"parallel"`
	// Challenge 是秒传挑战，只在 challenge 状态出现。
	Challenge *UploadChallenge `json:"challenge,omitempty"`
	// File 是入库后的文件信息，只在 completed 状态出现。
	File *FileInfo `json:"file,omitempty"`
	// CreatedAt 是会话创建时间。
	CreatedAt time.Time `json:"created_at"`
	// ExpiresAt 是会话到期时间，创建后 7 天。
	ExpiresAt time.Time `json:"expires_at"`
}

// UploadProofRequest 是 POST /api/v1/files/uploads/{upload_id}/proof 的请求：秒传应答。
type UploadProofRequest struct {
	// SHA256 是应答值，64 位小写十六进制。
	SHA256 string `json:"sha256"`
}

// UploadChunkResponse 是 PUT /api/v1/files/uploads/{upload_id}/chunks/{index} 的响应。
type UploadChunkResponse struct {
	// Index 是本块序号，从 0 开始。
	Index int `json:"index"`
	// ReceivedCount 是已收到的块数。
	ReceivedCount int `json:"received_count"`
	// ChunkCount 是总块数。
	ChunkCount int `json:"chunk_count"`
}

// FileInfo 是一个文件记录（GET /api/v1/files/{file_id} 的响应）。
// 同一内容（blob）可以有多条文件记录：每被发到一个会话、存入文件库、产生一个历史版本、收藏一次表情就新建一条。
type FileInfo struct {
	// ID 是文件 ID。
	ID int64 `json:"id"`
	// Name 是文件名。
	Name string `json:"name"`
	// Size 是字节数。
	Size int64 `json:"size"`
	// Mime 是 MIME 类型，服务端按扩展名确定。
	Mime string `json:"mime"`
	// SHA256 是整个文件的 SHA-256，客户端可用来校验下载结果。
	SHA256 string `json:"sha256"`
	// Purpose 是用途：chat、space、notice、sticker、open（头像不经文件接口访问）。
	Purpose string `json:"purpose"`
	// ConvID 是所属会话，purpose 为 chat 时出现。
	ConvID int64 `json:"conv_id,omitempty"`
	// SpaceID 是所属空间，purpose 为 space 时出现。
	SpaceID int64 `json:"space_id,omitempty"`
	// UploaderKind 是上传者类型：user 或 app。
	UploaderKind string `json:"uploader_kind"`
	// UploaderID 是上传者的用户 ID 或应用 ID；转发、存入文件库、恢复旧版本、收藏表情等产生的副本记为操作人。
	UploaderID int64 `json:"uploader_id"`
	// CreatedAt 是文件记录的创建时间，聊天文件的保留期按它计算。
	CreatedAt time.Time `json:"created_at"`
	// ThumbStatus 是缩略图状态：none、pending、ready、failed。
	ThumbStatus string `json:"thumb_status"`
	// Preview 是预览状态。
	Preview FilePreview `json:"preview"`
}

// FilePreview 是预览状态（GET /api/v1/files/{file_id}/preview 的响应，也嵌在 FileInfo 里）。
type FilePreview struct {
	// Kind 是预览方式：image、pdf、office、text、none。
	Kind string `json:"kind"`
	// Status 是预览状态：ready、queued、converting、failed、unsupported。
	Status string `json:"status"`
	// Reason 是 failed、unsupported 时的原因。
	Reason string `json:"reason,omitempty"`
	// ContentType 是 ready 时预览内容的类型，如 application/pdf。
	ContentType string `json:"content_type,omitempty"`
	// Truncated 为 true 表示文本文件超过 1 MB，预览只有前 1 MB。
	Truncated bool `json:"truncated,omitempty"`
}

// FileDownloadTicketResponse 是 POST /api/v1/files/{file_id}/download-ticket 的响应。
type FileDownloadTicketResponse struct {
	// Ticket 是一次性下载票据，dt_ 开头，5 分钟内有效，用一次即作废。
	Ticket string `json:"ticket"`
	// URL 是带票据的下载地址（相对路径），交给浏览器原生下载。
	URL string `json:"url"`
	// ExpiresAt 是票据失效时间。
	ExpiresAt time.Time `json:"expires_at"`
}

// FileDownloadQuery 是 GET /api/v1/files/{file_id}/download 的查询参数。
type FileDownloadQuery struct {
	// Ticket 是下载票据；带了它就不需要 Authorization 请求头。
	Ticket string `json:"ticket,omitempty" form:"ticket"`
}
