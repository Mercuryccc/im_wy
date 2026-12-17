package protocol

import "time"

// 搜索接口的结构，含义、权限和示例见 docs/api/http/search.md。
// 联系人和群在客户端本地搜索；后台人员检索见 admin.md，审计检索见 audit.md，知识库检索见 ai.md。

// 排序方式（Search…Query.Sort）。
const (
	SearchSortTime      = "time"      // 按时间从近到远，默认
	SearchSortRelevance = "relevance" // 按相关度，同分按时间
)

// 文件搜索范围（SearchFilesQuery.Scope）：聊天文件和文件库文件分开展示。
const (
	SearchFileScopeChat  = "chat"  // 聊天文件
	SearchFileScopeSpace = "space" // 文件库文件
)

// 命中片段里高亮的开始和结束标记（Unicode 私用区字符 U+E000、U+E001）。
// 片段其余部分是纯文本，客户端只把两个标记之间的文字加高亮，不要当 HTML 解析。
const (
	SearchHighlightStart = ""
	SearchHighlightEnd   = ""
)

// 搜索的错误码，HTTP 状态见 docs/api/http/search.md。
// 搜索服务不可用用通用错误码 unavailable（503）。
const (
	CodeSearchTooBroad = "search_too_broad" // 422 查询 2 秒内没完成：结果过多，请缩小范围
)

// SearchMessagesQuery 是 GET /api/v1/search/messages 的查询参数。
type SearchMessagesQuery struct {
	// Q 是关键词，去掉首尾空白后 1–100 个字；按普通文字匹配，不当作查询语法。
	Q string `json:"q" form:"q"`
	// ConvID 不为 0 时只搜这个会话（会话内搜索）。
	ConvID int64 `json:"conv_id,omitempty" form:"conv_id"`
	// SenderID 不为 0 时只搜这个人发的消息。
	SenderID int64 `json:"sender_id,omitempty" form:"sender_id"`
	// From 是起始时间（含）。
	From *time.Time `json:"from,omitempty" form:"from"`
	// To 是截止时间（不含）。
	To *time.Time `json:"to,omitempty" form:"to"`
	// Sort 是排序方式：time（默认）或 relevance。
	Sort string `json:"sort,omitempty" form:"sort"`
	// Limit 是每页条数，默认 50，最大 50。
	Limit int `json:"limit,omitempty" form:"limit"`
	// Cursor 是上一页的 next_cursor，首页不传。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
}

// SearchMessagesResponse 是 GET /api/v1/search/messages 的响应。
type SearchMessagesResponse struct {
	// Items 是命中的消息。
	Items []SearchMessageHit `json:"items"`
	// NextCursor 是下一页游标，为空表示没有下一页。
	NextCursor string `json:"next_cursor,omitempty"`
	// Total 是命中总数（近似值），最多 10000。
	Total int64 `json:"total"`
	// TotalCapped 为 true 表示命中数达到上限 10000，客户端显示“10000+”。
	TotalCapped bool `json:"total_capped,omitempty"`
	// Degraded 为 true 表示搜索服务不可用，本页是会话内搜索退回 MySQL 的结果。
	Degraded bool `json:"degraded,omitempty"`
	// Scanned 是 Degraded 时扫描的消息条数，最多 10000。
	Scanned int `json:"scanned,omitempty"`
}

// SearchMessageHit 是一条命中的消息。
type SearchMessageHit struct {
	// Message 是消息，结构见 docs/api/messages.md。
	Message Message `json:"message"`
	// Highlight 是命中片段，命中处用 SearchHighlightStart、SearchHighlightEnd 标出。
	Highlight string `json:"highlight"`
}

// SearchFilesQuery 是 GET /api/v1/search/files 的查询参数。
type SearchFilesQuery struct {
	// Q 是关键词，匹配文件名和文件正文（每个文件最多前 1 MB 文字）。
	Q string `json:"q" form:"q"`
	// Scope 是搜索范围：chat 或 space，必填。
	Scope string `json:"scope" form:"scope"`
	// ConvID 不为 0 时只搜这个会话的文件，scope 为 chat 时有效。
	ConvID int64 `json:"conv_id,omitempty" form:"conv_id"`
	// SpaceID 不为 0 时只搜这个空间的文件，scope 为 space 时有效。
	SpaceID int64 `json:"space_id,omitempty" form:"space_id"`
	// SenderID 不为 0 时只搜这个人发的文件，scope 为 chat 时有效。
	SenderID int64 `json:"sender_id,omitempty" form:"sender_id"`
	// From 是起始时间（含）：聊天文件按消息时间，文件库文件按最后修改时间。
	From *time.Time `json:"from,omitempty" form:"from"`
	// To 是截止时间（不含）。
	To *time.Time `json:"to,omitempty" form:"to"`
	// Sort 是排序方式：time（默认）或 relevance。
	Sort string `json:"sort,omitempty" form:"sort"`
	// Limit 是每页条数，默认 50，最大 50。
	Limit int `json:"limit,omitempty" form:"limit"`
	// Cursor 是上一页的 next_cursor，首页不传。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
}

// SearchFilesResponse 是 GET /api/v1/search/files 的响应。
type SearchFilesResponse struct {
	// Items 是命中的文件。
	Items []SearchFileHit `json:"items"`
	// NextCursor 是下一页游标，为空表示没有下一页。
	NextCursor string `json:"next_cursor,omitempty"`
	// Total 是命中总数（近似值），最多 10000。
	Total int64 `json:"total"`
	// TotalCapped 为 true 表示命中数达到上限 10000。
	TotalCapped bool `json:"total_capped,omitempty"`
}

// SearchFileHit 是一个命中的文件。聊天文件带会话和消息字段，文件库文件带空间和目录字段。
type SearchFileHit struct {
	// File 是文件引用：id、name、size、mime；预览和下载按 file.id 调文件接口。
	File FileRef `json:"file"`
	// NameHighlight 是文件名，命中处带高亮标记；没命中文件名时为原文件名。
	NameHighlight string `json:"name_highlight"`
	// ContentHighlights 是正文里的命中片段，最多 2 个；只命中文件名时为空。
	ContentHighlights []string `json:"content_highlights,omitempty"`
	// ConvID 是聊天文件所在的会话。
	ConvID int64 `json:"conv_id,omitempty"`
	// MsgID 是聊天文件所在消息的 ID。
	MsgID string `json:"msg_id,omitempty"`
	// Seq 是聊天文件所在消息的序号，用于定位到聊天。
	Seq int64 `json:"seq,omitempty"`
	// SenderKind、SenderID 是聊天文件的发送者。
	SenderKind string `json:"sender_kind,omitempty"`
	SenderID   int64  `json:"sender_id,omitempty"`
	// SentAt 是聊天文件所在消息的时间。
	SentAt *time.Time `json:"sent_at,omitempty"`
	// SpaceID 是文件库文件所在的空间。
	SpaceID int64 `json:"space_id,omitempty"`
	// EntryID 是文件库文件的目录项 ID，见 docs/api/http/spaces.md。
	EntryID int64 `json:"entry_id,omitempty"`
	// Path 是文件库文件所在目录的路径，如“技术方案/评审”；在根目录时为空。
	Path string `json:"path,omitempty"`
	// ModifiedBy 是文件库文件最后修改人的用户 ID。
	ModifiedBy int64 `json:"modified_by,omitempty"`
	// ModifiedAt 是文件库文件的最后修改时间。
	ModifiedAt *time.Time `json:"modified_at,omitempty"`
}

// SearchNoticesQuery 是 GET /api/v1/search/notices 的查询参数。
type SearchNoticesQuery struct {
	// Q 是关键词，匹配公告标题和正文。
	Q string `json:"q" form:"q"`
	// From 是发布时间的起点（含）。
	From *time.Time `json:"from,omitempty" form:"from"`
	// To 是发布时间的终点（不含）。
	To *time.Time `json:"to,omitempty" form:"to"`
	// Sort 是排序方式：time（默认）或 relevance。
	Sort string `json:"sort,omitempty" form:"sort"`
	// Limit 是每页条数，默认 50，最大 50。
	Limit int `json:"limit,omitempty" form:"limit"`
	// Cursor 是上一页的 next_cursor，首页不传。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
}

// SearchNoticesResponse 是 GET /api/v1/search/notices 的响应。
type SearchNoticesResponse struct {
	// Items 是命中的公告。
	Items []SearchNoticeHit `json:"items"`
	// NextCursor 是下一页游标，为空表示没有下一页。
	NextCursor string `json:"next_cursor,omitempty"`
	// Total 是命中总数（近似值），最多 10000。
	Total int64 `json:"total"`
	// TotalCapped 为 true 表示命中数达到上限 10000。
	TotalCapped bool `json:"total_capped,omitempty"`
}

// SearchNoticeHit 是一条命中的公告。详情用 docs/api/http/notices.md 的接口取。
type SearchNoticeHit struct {
	// NoticeID 是公告 ID。
	NoticeID int64 `json:"notice_id"`
	// Title 是原标题。
	Title string `json:"title"`
	// TitleHighlight 是标题，命中处带高亮标记。
	TitleHighlight string `json:"title_highlight"`
	// BodyHighlights 是正文（去掉格式后的纯文本）里的命中片段，最多 2 个。
	BodyHighlights []string `json:"body_highlights,omitempty"`
	// PublisherID 是发布人的用户 ID。
	PublisherID int64 `json:"publisher_id"`
	// PublishedAt 是发布时间。
	PublishedAt time.Time `json:"published_at"`
	// Important 为 true 表示重要公告。
	Important bool `json:"important,omitempty"`
}
