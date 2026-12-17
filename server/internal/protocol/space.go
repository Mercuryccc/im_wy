package protocol

import "time"

// 文件库接口（/api/v1/spaces）的请求、响应和 event.push 结构，含义、权限和示例见 docs/api/http/spaces.md。

// 空间类型（Space.Kind）。
const (
	SpaceKindDept  = "dept"  // 部门空间，每个部门自动有一个
	SpaceKindGroup = "group" // 群空间，由群主开启
)

// 空间权限（Space.MyPerm、SpaceMember.Perm）。
const (
	SpacePermAdmin     = "admin"     // 空间管理员：部门管理员或群主，可设只读成员
	SpacePermReadWrite = "readwrite" // 读写成员（默认）：上传、建目录、移动、重命名、删除
	SpacePermReadOnly  = "readonly"  // 只读成员：只能浏览、下载、预览
)

// 目录项类型（SpaceEntry.Kind）。
const (
	SpaceEntryDir  = "dir"  // 目录
	SpaceEntryFile = "file" // 文件
)

// 目录列表的排序字段（SpaceEntriesQuery.Sort）。
const (
	SpaceSortUpdatedAt = "updated_at" // 按修改时间（默认）
	SpaceSortName      = "name"       // 按名称
	SpaceSortSize      = "size"       // 按大小，目录按名称
)

// 排序方向（SpaceEntriesQuery.Order）。
const (
	SpaceOrderAsc  = "asc"  // 升序
	SpaceOrderDesc = "desc" // 降序
)

// 文件的 AI 知识库状态（SpaceEntry.KBStatus），取自「AI 助手 · 知识库问答服务」的索引状态。
const (
	SpaceKBPending = "pending" // 解析中
	SpaceKBDone    = "done"    // 已入库
	SpaceKBFailed  = "failed"  // 入库失败
	SpaceKBSkipped = "skipped" // 不入库，如压缩包、图片
)

// 文件库的 event.push 类型（kind）。
const (
	EventSpaceEntriesChanged = "space_entries_changed" // 空间里的目录有变化，d 为 SpaceEntriesChangedEvent
	EventSpaceUpdated        = "space_updated"         // 空间本身或我的权限有变化，d 为 SpaceUpdatedEvent
)

// 文件库模块的错误码。跨模块的 space_readonly、space_quota_exceeded 在 codes.go，上传到空间时 files 模块也返回它们。
const CodeSpaceNameExists = "space_name_exists" // 409 目标目录已有同名项

// Space 是一个文件库空间。
type Space struct {
	// ID 是空间 ID。
	ID int64 `json:"id"`
	// Kind 是空间类型：dept、group。
	Kind string `json:"kind"`
	// Name 是空间名称，由服务端按部门名、群名生成，如“信息技术部空间”“项目周会群空间”。
	Name string `json:"name"`
	// Dept 是部门空间所属的部门；群空间没有。
	Dept *DeptRef `json:"dept,omitempty"`
	// ConvID 是群空间所属的群；部门空间没有。
	ConvID int64 `json:"conv_id,omitempty"`
	// MemberCount 是成员人数。
	MemberCount int `json:"member_count"`
	// MyPerm 是我的权限：admin、readwrite、readonly；系统管理员的容量列表里没有。
	MyPerm string `json:"my_perm,omitempty"`
	// QuotaBytes 是容量，字节。
	QuotaBytes int64 `json:"quota_bytes"`
	// UsedBytes 是已用，字节，含回收站里的文件。
	UsedBytes int64 `json:"used_bytes"`
	// CreatedAt 是创建（开启）时间。
	CreatedAt time.Time `json:"created_at"`
}

// SpacePathItem 是路径上的一级目录。
type SpacePathItem struct {
	// ID 是目录项 ID。
	ID int64 `json:"id"`
	// Name 是目录名。
	Name string `json:"name"`
}

// SpaceEntry 是空间里的一个目录项：目录或文件。
type SpaceEntry struct {
	// ID 是目录项 ID。
	ID int64 `json:"id"`
	// SpaceID 是所在空间。
	SpaceID int64 `json:"space_id"`
	// ParentID 是上级目录，0 表示根目录。
	ParentID int64 `json:"parent_id"`
	// Kind 是类型：dir、file。
	Kind string `json:"kind"`
	// Name 是名称；文件的 File.Name 与它一致。
	Name string `json:"name"`
	// File 是文件引用，只有 kind 为 file 时有；预览和下载按 File.ID 走 docs/api/http/files.md。
	File *FileRef `json:"file,omitempty"`
	// DirCount 是直接下级的目录数，只有 kind 为 dir 时有，缺省为 0。
	DirCount int `json:"dir_count,omitempty"`
	// FileCount 是直接下级的文件数，只有 kind 为 dir 时有，缺省为 0。
	FileCount int `json:"file_count,omitempty"`
	// KBStatus 是 AI 知识库状态：pending、done、failed、skipped；只有文件有，知识库没开时缺省。
	KBStatus string `json:"kb_status,omitempty"`
	// UpdatedBy 是最后修改人。
	UpdatedBy UserRef `json:"updated_by"`
	// UpdatedAt 是最后修改时间。
	UpdatedAt time.Time `json:"updated_at"`
	// Path 只在详情里返回：从根目录下第一级到上级目录的各级目录，在根目录下时为空数组。
	Path []SpacePathItem `json:"path,omitempty"`
}

// SpaceListQuery 是 GET /api/v1/spaces 的查询参数，都可选。
type SpaceListQuery struct {
	// Kind 只返回这种空间：dept、group。
	Kind string `json:"kind,omitempty" form:"kind"`
	// DeptID 只返回这个部门的空间。
	DeptID int64 `json:"dept_id,omitempty" form:"dept_id"`
	// ConvID 只返回这个群的空间。
	ConvID int64 `json:"conv_id,omitempty" form:"conv_id"`
}

// SpaceListResponse 是 GET /api/v1/spaces 的响应，不分页。
type SpaceListResponse struct {
	// Items 是我能访问的空间，部门空间在前、群空间在后，各自按名称排序。
	Items []Space `json:"items"`
}

// SpaceOpenRequest 是 POST /api/v1/spaces 的请求：群主为本群开启群空间。
type SpaceOpenRequest struct {
	// ConvID 是群的会话 ID，必须是群聊。
	ConvID int64 `json:"conv_id"`
}

// SpaceRecentQuery 是 GET /api/v1/spaces/recent 的查询参数。
type SpaceRecentQuery struct {
	// Limit 是条数，默认 10，最大 50。
	Limit int `json:"limit,omitempty" form:"limit"`
}

// SpaceRecentItem 是最近修改的一个文件。
type SpaceRecentItem struct {
	// SpaceName 是所在空间的名称。
	SpaceName string `json:"space_name"`
	// Entry 是文件目录项。
	Entry SpaceEntry `json:"entry"`
}

// SpaceRecentResponse 是 GET /api/v1/spaces/recent 的响应。
type SpaceRecentResponse struct {
	// Items 是我能访问的空间里最近修改的文件，按修改时间倒序，不含回收站里的。
	Items []SpaceRecentItem `json:"items"`
}

// SpaceEntriesQuery 是 GET /api/v1/spaces/{space_id}/entries 的查询参数。
type SpaceEntriesQuery struct {
	// ParentID 是要列出的目录，0 或不填表示根目录。
	ParentID int64 `json:"parent_id,omitempty" form:"parent_id"`
	// Sort 是排序字段：updated_at（默认）、name、size；目录总在文件前面。
	Sort string `json:"sort,omitempty" form:"sort"`
	// Order 是排序方向：desc（默认）、asc；按名称时默认 asc。
	Order string `json:"order,omitempty" form:"order"`
	// Limit 是每页条数，默认 50，最大 200。
	Limit int `json:"limit,omitempty" form:"limit"`
	// Cursor 是上一页返回的 next_cursor，首页不传。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
}

// SpaceEntriesResponse 是 GET /api/v1/spaces/{space_id}/entries 的响应。
type SpaceEntriesResponse struct {
	// Items 是目录的直接下级，不带 Path。
	Items []SpaceEntry `json:"items"`
	// NextCursor 是下一页游标，没有更多时为空。
	NextCursor string `json:"next_cursor,omitempty"`
	// Path 是当前目录的路径，从根目录下第一级到当前目录本身；在根目录时为空数组。
	Path []SpacePathItem `json:"path"`
	// DirCount 是当前目录的直接下级目录数。
	DirCount int `json:"dir_count"`
	// FileCount 是当前目录的直接下级文件数。
	FileCount int `json:"file_count"`
}

// SpaceMkdirRequest 是 POST /api/v1/spaces/{space_id}/dirs 的请求。
type SpaceMkdirRequest struct {
	// ParentID 是上级目录，0 为根目录。
	ParentID int64 `json:"parent_id"`
	// Name 是目录名。
	Name string `json:"name"`
}

// SpaceAddFileRequest 是 POST /api/v1/spaces/{space_id}/files 的请求：上传到空间，或把聊天文件存入文件库。
type SpaceAddFileRequest struct {
	// ParentID 是目标目录，0 为根目录。
	ParentID int64 `json:"parent_id"`
	// FileID 是文件 ID：本人用 purpose=space 上传到本空间的文件，或本人有权下载的聊天文件、其他空间的文件。
	FileID int64 `json:"file_id"`
	// Name 是名称，不填用文件原名。
	Name string `json:"name,omitempty"`
}

// SpaceRenameRequest 是 PATCH /api/v1/spaces/{space_id}/entries/{entry_id} 的请求。
type SpaceRenameRequest struct {
	// Name 是新名称。
	Name string `json:"name"`
}

// SpaceMoveRequest 是 POST /api/v1/spaces/{space_id}/entries/{entry_id}/move 的请求。
type SpaceMoveRequest struct {
	// ParentID 是本空间里的目标目录，0 为根目录。
	ParentID int64 `json:"parent_id"`
}

// SpaceTrashQuery 是 GET /api/v1/spaces/{space_id}/trash 的查询参数。
type SpaceTrashQuery struct {
	// Limit 是每页条数，默认 50，最大 200。
	Limit int `json:"limit,omitempty" form:"limit"`
	// Cursor 是上一页返回的 next_cursor，首页不传。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
}

// SpaceTrashItem 是回收站里的一项（被直接删除的目录项）。
type SpaceTrashItem struct {
	// Entry 是删除时的目录项。
	Entry SpaceEntry `json:"entry"`
	// OriginalPath 是删除前所在的目录，如“技术方案 / 2026”；在根目录时为空字符串。
	OriginalPath string `json:"original_path"`
	// DeletedBy 是删除人。
	DeletedBy UserRef `json:"deleted_by"`
	// DeletedAt 是删除时间。
	DeletedAt time.Time `json:"deleted_at"`
	// PurgeAt 是到期彻底删除的时间。
	PurgeAt time.Time `json:"purge_at"`
}

// SpaceTrashResponse 是 GET /api/v1/spaces/{space_id}/trash 的响应。
type SpaceTrashResponse struct {
	// Items 是回收站里的项，按删除时间倒序。
	Items []SpaceTrashItem `json:"items"`
	// NextCursor 是下一页游标，没有更多时为空。
	NextCursor string `json:"next_cursor,omitempty"`
}

// SpaceRestoreRequest 是 POST /api/v1/spaces/{space_id}/trash/{entry_id}/restore 的请求，可为空。
type SpaceRestoreRequest struct {
	// Name 是恢复时改用的名称，用于解决同名冲突；不填保留原名。
	Name string `json:"name,omitempty"`
}

// SpaceMembersQuery 是 GET /api/v1/spaces/{space_id}/members 的查询参数。
type SpaceMembersQuery struct {
	// Keyword 按姓名、拼音、工号筛选。
	Keyword string `json:"keyword,omitempty" form:"keyword"`
	// Perm 只看某种权限：admin、readwrite、readonly。
	Perm string `json:"perm,omitempty" form:"perm"`
	// Limit 是每页条数，默认 50，最大 200。
	Limit int `json:"limit,omitempty" form:"limit"`
	// Cursor 是上一页返回的 next_cursor，首页不传。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
}

// SpaceMember 是空间的一个成员及其权限。
type SpaceMember struct {
	// User 是成员。
	User UserRef `json:"user"`
	// Perm 是权限：admin、readwrite、readonly。
	Perm string `json:"perm"`
}

// SpaceMembersResponse 是 GET /api/v1/spaces/{space_id}/members 的响应。
type SpaceMembersResponse struct {
	// Items 是成员，按权限、再按姓名排序。
	Items []SpaceMember `json:"items"`
	// NextCursor 是下一页游标，没有更多时为空。
	NextCursor string `json:"next_cursor,omitempty"`
}

// SpaceSetMemberRequest 是 PATCH /api/v1/spaces/{space_id}/members/{user_id} 的请求。
type SpaceSetMemberRequest struct {
	// Perm 是新权限，只能是 readonly 或 readwrite。
	Perm string `json:"perm"`
}

// SpaceQuotaListQuery 是 GET /api/v1/spaces/quotas 的查询参数（系统管理员）。
type SpaceQuotaListQuery struct {
	// Kind 只看这种空间：dept、group。
	Kind string `json:"kind,omitempty" form:"kind"`
	// Keyword 按空间名称筛选。
	Keyword string `json:"keyword,omitempty" form:"keyword"`
	// Limit 是每页条数，默认 50，最大 200。
	Limit int `json:"limit,omitempty" form:"limit"`
	// Cursor 是上一页返回的 next_cursor，首页不传。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
}

// SpaceQuotaListResponse 是 GET /api/v1/spaces/quotas 的响应。
type SpaceQuotaListResponse struct {
	// Items 是全部空间（没有 my_perm），按已用比例从高到低排序。
	Items []Space `json:"items"`
	// NextCursor 是下一页游标，没有更多时为空。
	NextCursor string `json:"next_cursor,omitempty"`
}

// SpaceSetQuotaRequest 是 PUT /api/v1/spaces/{space_id}/quota 的请求（系统管理员）。
type SpaceSetQuotaRequest struct {
	// QuotaBytes 是新容量，字节，不小于 0；可以小于已用。
	QuotaBytes int64 `json:"quota_bytes"`
}

// SpaceEntriesChangedEvent 是 event.push 的 space_entries_changed：空间里的目录有变化。
// 发给该空间成员的在线终端，同一空间 2 秒内的变化合并成一条。
type SpaceEntriesChangedEvent struct {
	// Kind 固定为 "space_entries_changed"。
	Kind string `json:"kind"`
	// SpaceID 是空间 ID。
	SpaceID int64 `json:"space_id"`
	// DirIDs 是内容有变化的目录，0 表示根目录。
	DirIDs []int64 `json:"dir_ids"`
}

// SpaceUpdatedEvent 是 event.push 的 space_updated：空间本身或我在空间里的权限有变化，
// 客户端重新拉取空间列表。
type SpaceUpdatedEvent struct {
	// Kind 固定为 "space_updated"。
	Kind string `json:"kind"`
	// SpaceID 是空间 ID。
	SpaceID int64 `json:"space_id"`
}
