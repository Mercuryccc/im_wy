package protocol

// 本文件对应 docs/api/http/stickers.md（/api/v1/stickers：收藏表情）。
// sticker 消息的内容 StickerContent 在 message.go。

import "time"

// 收藏表情的限制（默认值，见 docs/api/http/stickers.md「可调的默认值」）。
const (
	StickerMaxCount = 300     // 每人最多收藏 300 个表情
	StickerMaxBytes = 1048576 // 单个表情图片最大 1 MB
	StickerMaxEdge  = 2048    // 表情图片的宽、高最大 2048 像素：打开会话就按原图显示，几 KB 的文件也能解出很大的画面
)

// 收藏表情的错误码，HTTP 状态见 docs/api/http/stickers.md。
const (
	CodeStickerFull = "sticker_full" // 409 收藏的表情已达上限；details.max_count 为上限
)

// StickerFullDetails 是 sticker_full 的 details。
type StickerFullDetails struct {
	// MaxCount 是收藏上限，即 StickerMaxCount。
	MaxCount int `json:"max_count"`
}

// event.push 的 kind：本人的收藏表情有变化，客户端重新取列表。
const (
	EventStickersChanged = "stickers_changed"
)

// Sticker 是本人收藏的一个表情。
type Sticker struct {
	// ID 是收藏表情的 ID，删除和排序时用。
	ID int64 `json:"id"`
	// File 是表情图片（用途 sticker 的文件记录），发 sticker 消息时填它的 id。
	File FileRef `json:"file"`
	// Width、Height 是图片像素尺寸，由服务端读取图片得到。
	Width  int `json:"width"`
	Height int `json:"height"`
	// CreatedAt 是添加时间。
	CreatedAt time.Time `json:"created_at"`
}

// StickerListResponse 是 GET /api/v1/stickers 的响应。
type StickerListResponse struct {
	// Items 是本人的全部收藏表情，按本人排好的顺序。
	Items []Sticker `json:"items"`
}

// StickerAddRequest 是 POST /api/v1/stickers 的请求：把一张图片加进收藏表情。响应为 Sticker。
type StickerAddRequest struct {
	// FileID 是图片的文件 ID：本人上传的、用途为 sticker 的文件，或本人能看到的图片、表情消息里的文件。
	FileID int64 `json:"file_id"`
}

// StickerOrderRequest 是 PUT /api/v1/stickers/order 的请求：整体调整顺序。
type StickerOrderRequest struct {
	// IDs 是本人全部收藏表情的 ID，按新的顺序排列，必须恰好是当前的全部。
	IDs []int64 `json:"ids"`
}

// StickersChangedEvent 是 event.push 里 kind 为 stickers_changed 的 d。
// 本人添加、删除、排序收藏表情后推给本人的全部在线终端，客户端收到后重新调 GET /api/v1/stickers。
type StickersChangedEvent struct {
	// Kind 固定为 "stickers_changed"。
	Kind string `json:"kind"`
}
