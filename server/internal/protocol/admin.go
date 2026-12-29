package protocol

import "time"

// 管理后台接口（/api/v1/admin）的请求、响应和事件，规则、错误码和示例见 docs/api/http/admin.md。
// 管理角色的取值沿用 auth.go 的 AuthRole 开头的常量；人员的部门与职务沿用 org.go 的 OrgMembership。
// 运行监控、告警、后台任务、集群与备份见 monitor.go；操作日志见 audit.go。
// 管理角色只有系统管理员和部门管理员；部门管理员的管理范围含所管部门的全部下级部门。

// admin 模块的错误码，HTTP 状态和 details 见 docs/api/http/admin.md。
const (
	CodeAdminDeviceWiped          = "device_wiped"          // 403 本终端已被管理员远程擦除；auth、刷新、登录都可能返回，details 见 AdminDeviceWipedDetails
	CodeAdminWipeNotSupported     = "wipe_not_supported"    // 400 浏览器端不在本地保存数据，只能强制下线
	CodeAdminSelfOperation        = "self_operation"        // 409 不能对自己做这个操作：禁用自己、撤销自己的系统管理员、下线自己正在用的终端
	CodeAdminBuiltinAccount       = "builtin_account"       // 403 系统内置管理员不能禁用、不能在后台重置密码，工号、部门和系统管理员角色不能改
	CodeAdminLastSysadmin         = "last_sysadmin"         // 409 至少要保留一名账号正常的系统管理员
	CodeAdminDeptNotEmpty         = "dept_not_empty"        // 409 部门里还有人、下级部门或被引用；details 见 AdminDeptNotEmptyDetails
	CodeAdminRegistrationReviewed = "registration_reviewed" // 409 注册申请已被处理过（已通过或已退回），或申请人刚改过内容
	CodeAdminImportBadFile        = "import_bad_file"       // 400 导入文件不是本系统的模板、不是 xlsx、超过大小或行数；details.reason
	CodeAdminImportExpired        = "import_expired"        // 410 校验结果已过期或已导入，需要重新上传
	CodeAdminPasswordsUnavailable = "passwords_unavailable" // 410 初始密码清单已下载过或已过期
	CodeAdminSelfIPExcluded       = "self_ip_excluded"      // 409 保存后你当前的 IP 将不能登录；details.ip
)

// AdminForbiddenDetails 是后台接口 forbidden 的 details：部门管理员越权时列出越权的字段，例如 ["depts"]。
// 注意与 invalid_request 不同：这里的 fields 是字段名数组，不是“字段 → 原因”的对象；没有具体字段时不带 details。
type AdminForbiddenDetails struct {
	// Fields 是越权的请求字段。
	Fields []string `json:"fields"`
}

// event.push 的 kind：远程擦除本终端的本地数据。
const EventDeviceWipe = "device_wipe"

// ---------------------------------------------------------------------------
// 人员
// ---------------------------------------------------------------------------

// 账号状态（AdminUser.State）。
const (
	AdminUserStateActive       = "active"        // 正常
	AdminUserStateNotActivated = "not_activated" // 待激活：管理员新建或导入后还没有登录过
	AdminUserStateLocked       = "locked"        // 已锁定：连续输错密码，到时自动解锁
	AdminUserStateDisabled     = "disabled"      // 已禁用
)

// 账号来源（AdminUser.Source）。
const (
	AdminSourceBuiltin  = "builtin"  // 系统内置（安装时生成的 admin）
	AdminSourceManual   = "manual"   // 后台新建
	AdminSourceImport   = "import"   // Excel 导入
	AdminSourceRegister = "register" // 自助注册，审核通过后开通
)

// AdminUser 是后台看到的一个人员账号。
type AdminUser struct {
	// ID 是用户 ID。
	ID int64 `json:"id"`
	// DisplayName 是姓名。
	DisplayName string `json:"display_name"`
	// Username 是登录账号：普通账号等于工号；系统内置管理员为 admin。
	Username string `json:"username"`
	// EmployeeNo 是工号；系统内置管理员为空。
	EmployeeNo string `json:"employee_no"`
	// Phone 是手机号。
	Phone string `json:"phone"`
	// Email 是邮箱，可空；填了就全单位唯一（不区分大小写，保存为小写），开放接口按邮箱换用户 ID 时用它。
	Email string `json:"email,omitempty"`
	// JoinedOn 是入职日期，格式 YYYY-MM-DD，可空。
	JoinedOn string `json:"joined_on,omitempty"`
	// Office 是办公室，可空。
	Office string `json:"office,omitempty"`
	// Depts 是所属部门、职务和排序，主部门在最前。
	Depts []OrgMembership `json:"depts"`
	// Roles 是管理角色；普通用户为空列表。
	Roles []AuthRole `json:"roles"`
	// State 是账号状态：active、not_activated、locked、disabled。
	State string `json:"state"`
	// DisabledReason 是禁用原因，例如“离职”；只在 disabled 时可能出现。
	DisabledReason string `json:"disabled_reason,omitempty"`
	// DisabledAt 是禁用时间，只在 disabled 时出现。
	DisabledAt *time.Time `json:"disabled_at,omitempty"`
	// LockedUntil 是自动解锁时间，只在 locked 时出现。
	LockedUntil *time.Time `json:"locked_until,omitempty"`
	// Source 是账号来源：builtin、manual、import、register。
	Source string `json:"source"`
	// Builtin 为 true 表示系统内置管理员：不能禁用，工号、部门和系统管理员角色不能改。
	Builtin bool `json:"builtin"`
	// LastLoginAt 是最近一次登录成功的时间，从未登录为 null。
	LastLoginAt *time.Time `json:"last_login_at"`
	// CreatedAt 是账号创建时间。
	CreatedAt time.Time `json:"created_at"`
}

// AdminUserListRequest 是 GET /api/v1/admin/users 的查询参数。
type AdminUserListRequest struct {
	// DeptID 是按部门筛选；默认连同下级部门。
	DeptID int64 `json:"dept_id,omitempty" form:"dept_id"`
	// DirectOnly 为 true 时只列直属该部门的人。
	DirectOnly bool `json:"direct_only,omitempty" form:"direct_only"`
	// State 是按账号状态筛选：active、not_activated、locked、disabled。
	State string `json:"state,omitempty" form:"state"`
	// Source 是按账号来源筛选：builtin、manual、import、register。
	Source string `json:"source,omitempty" form:"source"`
	// Role 是按管理角色筛选：sysadmin、dept_admin。
	Role string `json:"role,omitempty" form:"role"`
	// JoinedFrom、JoinedTo 是入职日期范围（YYYY-MM-DD，含两端）。
	JoinedFrom string `json:"joined_from,omitempty" form:"joined_from"`
	JoinedTo   string `json:"joined_to,omitempty" form:"joined_to"`
	// Q 是在姓名、工号、手机号、邮箱里查找的片段。
	Q string `json:"q,omitempty" form:"q"`
	// Page 是页码，从 1 开始，默认 1。
	Page int `json:"page,omitempty" form:"page"`
	// PageSize 是每页条数，默认 20，最大 100。
	PageSize int `json:"page_size,omitempty" form:"page_size"`
}

// AdminUserListResponse 是 GET /api/v1/admin/users 的响应。
type AdminUserListResponse struct {
	// Items 是本页人员。
	Items []AdminUser `json:"items"`
	// Total 是符合条件的总人数。
	Total int `json:"total"`
}

// AdminUserCreateRequest 是 POST /api/v1/admin/users 的请求。
type AdminUserCreateRequest struct {
	// DisplayName 是姓名，最多 32 字。
	DisplayName string `json:"display_name"`
	// EmployeeNo 是工号，也是登录账号，最多 32 个字符。
	EmployeeNo string `json:"employee_no"`
	// Phone 是手机号，11 位数字。
	Phone string `json:"phone"`
	// Email 是邮箱，可空；填了不能与已有人员重复（不区分大小写）。
	Email string `json:"email,omitempty"`
	// JoinedOn 是入职日期，YYYY-MM-DD，可空。
	JoinedOn string `json:"joined_on,omitempty"`
	// Office 是办公室，最多 64 字，可空。
	Office string `json:"office,omitempty"`
	// Depts 是所属部门，至少一个，有且只有一个 primary；主部门的职务必填。
	Depts []OrgMembership `json:"depts"`
}

// AdminUserCreateResponse 是新建人员的响应。
type AdminUserCreateResponse struct {
	// User 是新建的人员。
	User AdminUser `json:"user"`
	// InitialPassword 是服务端随机生成的初始密码，只在本响应里出现一次，服务端不再保存明文。
	InitialPassword string `json:"initial_password"`
}

// AdminUserUpdateRequest 是 PATCH /api/v1/admin/users/{user_id} 的请求，只改出现的字段。
type AdminUserUpdateRequest struct {
	// DisplayName 是姓名。
	DisplayName *string `json:"display_name,omitempty"`
	// EmployeeNo 是工号；改工号即改登录账号。只有系统管理员能改。
	EmployeeNo *string `json:"employee_no,omitempty"`
	// Phone 是手机号。
	Phone *string `json:"phone,omitempty"`
	// Email 是邮箱；传空字符串表示清空，填了不能与别人重复。
	Email *string `json:"email,omitempty"`
	// JoinedOn 是入职日期；传空字符串表示清空。
	JoinedOn *string `json:"joined_on,omitempty"`
	// Office 是办公室，最多 64 字；传空字符串表示清空。
	Office *string `json:"office,omitempty"`
	// Depts 出现时整体替换所属部门。部门管理员也传完整列表：管理范围外的条目必须原样保留，
	// 范围内的条目可以增删改，改后主部门仍须在管理范围内。用指针区分没传和空列表（空列表返回 invalid_request）。
	Depts *[]OrgMembership `json:"depts,omitempty"`
}

// AdminUserDisableRequest 是 POST /api/v1/admin/users/{user_id}/disable 的请求。
type AdminUserDisableRequest struct {
	// Reason 是禁用原因，例如“离职”，最多 32 字，可空。
	Reason string `json:"reason,omitempty"`
}

// AdminUserDisableResponse 是禁用账号的响应。
type AdminUserDisableResponse struct {
	// User 是禁用后的人员。
	User AdminUser `json:"user"`
	// TransferredGroups 是群主已转给别人的群数。
	TransferredGroups int `json:"transferred_groups"`
	// UntransferredGroups 是群里没有其他可用成员、没有转让的群数。
	UntransferredGroups int `json:"untransferred_groups"`
	// Incomplete 为 true 表示账号已经禁用，但转让群主或删除文件夹共享时出错、没有做完；再禁用一次会接着做。
	Incomplete bool `json:"incomplete,omitempty"`
}

// AdminPasswordResetResponse 是 POST /api/v1/admin/users/{user_id}/reset-password 的响应。
type AdminPasswordResetResponse struct {
	// InitialPassword 是新的随机初始密码，只在本响应里出现一次。
	InitialPassword string `json:"initial_password"`
	// MustChangePassword 为 true 表示用户下次登录须先改密码（按密码策略的设置）。
	MustChangePassword bool `json:"must_change_password"`
}

// 批量操作（AdminUserBatchRequest.Action）。
const (
	AdminBatchDisable       = "disable"        // 禁用账号，可带 reason
	AdminBatchResetPassword = "reset_password" // 重置密码
	AdminBatchMoveDept      = "move_dept"      // 把 from_dept_id 的部门关系换成 to_dept_id
)

// AdminUserBatchRequest 是 POST /api/v1/admin/users/batch 的请求。
type AdminUserBatchRequest struct {
	// Action 是操作：disable、reset_password、move_dept。
	Action string `json:"action"`
	// UserIDs 是要操作的人员，最多 200 个。
	UserIDs []int64 `json:"user_ids"`
	// Reason 是禁用原因，只用于 disable。
	Reason string `json:"reason,omitempty"`
	// FromDeptID、ToDeptID 只用于 move_dept：原部门和新部门；职务、主部门标记和排序沿用原部门条目。
	// 部门管理员调用时两个部门都须在管理范围内。
	FromDeptID int64 `json:"from_dept_id,omitempty"`
	ToDeptID   int64 `json:"to_dept_id,omitempty"`
}

// AdminUserBatchResult 是批量操作里一个人的结果。
type AdminUserBatchResult struct {
	// UserID 是用户 ID。
	UserID int64 `json:"user_id"`
	// OK 为 true 表示成功。
	OK bool `json:"ok"`
	// Err 是失败原因，错误码与单个操作相同。
	Err *Error `json:"err,omitempty"`
	// InitialPassword 是重置后的初始密码，只在 reset_password 成功时出现一次。
	InitialPassword string `json:"initial_password,omitempty"`
	// Incomplete 只用于 disable：为 true 时账号已经禁用，但转让群主或删除共享没有做完，再禁用一次会接着做。
	Incomplete bool `json:"incomplete,omitempty"`
}

// AdminUserBatchResponse 是批量操作的响应，顺序同 user_ids。
type AdminUserBatchResponse struct {
	// Items 是每个人的结果。
	Items []AdminUserBatchResult `json:"items"`
}

// AdminUserExportRequest 是 POST /api/v1/admin/users/export 的请求：按筛选条件或所选人员导出 Excel。
type AdminUserExportRequest struct {
	// UserIDs 不为空时只导出这些人（“导出所选”），忽略其余条件。
	UserIDs []int64 `json:"user_ids,omitempty"`
	// DeptID、DirectOnly、State、Source、Role、JoinedFrom、JoinedTo、Q 同人员列表的筛选条件。
	DeptID     int64  `json:"dept_id,omitempty"`
	DirectOnly bool   `json:"direct_only,omitempty"`
	State      string `json:"state,omitempty"`
	Source     string `json:"source,omitempty"`
	Role       string `json:"role,omitempty"`
	JoinedFrom string `json:"joined_from,omitempty"`
	JoinedTo   string `json:"joined_to,omitempty"`
	Q          string `json:"q,omitempty"`
}

// AdminLockedUser 是一个因连续输错密码而锁定的账号。
type AdminLockedUser struct {
	// User 是被锁定的人。
	User UserRef `json:"user"`
	// Username 是工号。
	Username string `json:"username"`
	// Source 是账号来源。
	Source string `json:"source"`
	// LockedAt 是锁定时间。
	LockedAt time.Time `json:"locked_at"`
	// LockedUntil 是自动解锁时间。
	LockedUntil time.Time `json:"locked_until"`
	// IP 是最后一次输错密码的来源 IP。
	IP string `json:"ip"`
	// FailedCount 是连续输错的次数。
	FailedCount int `json:"failed_count"`
}

// AdminLockedUserListResponse 是 GET /api/v1/admin/locked-users 的响应。
type AdminLockedUserListResponse struct {
	// Items 是当前处于锁定状态的账号，按锁定时间从新到旧。
	Items []AdminLockedUser `json:"items"`
}

// AdminUserSearchRequest 是 GET /api/v1/admin/user-search 的查询参数。
type AdminUserSearchRequest struct {
	// Q 是关键词：姓名、全拼、拼音首字母、工号或部门名，1 到 100 字。
	Q string `json:"q" form:"q"`
	// Limit 是最多返回几条，默认 20，最大 50。
	Limit int `json:"limit,omitempty" form:"limit"`
}

// AdminUserSearchHit 是人员检索的一条结果。
type AdminUserSearchHit struct {
	// User 是人员。
	User UserRef `json:"user"`
	// Username 是工号。
	Username string `json:"username"`
	// Depts 是所属部门，主部门在最前。
	Depts []DeptRef `json:"depts"`
	// State 是账号状态，已禁用的人也会出现（查操作日志时要按离职人员查）。
	State string `json:"state"`
}

// AdminUserSearchResponse 是 GET /api/v1/admin/user-search 的响应，按相关度排列。
type AdminUserSearchResponse struct {
	// Items 是命中的人员。
	Items []AdminUserSearchHit `json:"items"`
}

// ---------------------------------------------------------------------------
// 管理角色
// ---------------------------------------------------------------------------

// AdminRoleHolder 是持有一个管理角色的人。
type AdminRoleHolder struct {
	// User 是人员。
	User UserRef `json:"user"`
	// Username 是工号或登录账号。
	Username string `json:"username"`
	// Role 是角色：sysadmin、dept_admin。
	Role string `json:"role"`
	// Dept 是部门管理员所管的部门，只在 dept_admin 时出现。
	Dept *DeptRef `json:"dept,omitempty"`
}

// AdminRoleListResponse 是 GET /api/v1/admin/roles 的响应。
type AdminRoleListResponse struct {
	// Items 是全部管理角色，按 sysadmin、dept_admin 排列。
	Items []AdminRoleHolder `json:"items"`
}

// AdminRoleGrant 是设置角色时的一项。
type AdminRoleGrant struct {
	// Role 是角色：sysadmin、dept_admin。
	Role string `json:"role"`
	// DeptID 是所管部门，只在 dept_admin 时必填；此人必须是该部门的直属成员。
	DeptID int64 `json:"dept_id,omitempty"`
}

// AdminSetRolesRequest 是 PUT /api/v1/admin/users/{user_id}/roles 的请求：整体替换此人的管理角色。
type AdminSetRolesRequest struct {
	// Roles 是新的角色列表；空列表表示撤销全部管理角色。
	Roles []AdminRoleGrant `json:"roles"`
}

// ---------------------------------------------------------------------------
// 部门
// ---------------------------------------------------------------------------

// AdminUserRef 是后台列表里引用的一个人，带上部门和职务，重名时分得清是谁。
type AdminUserRef struct {
	// ID 是用户 ID。
	ID int64 `json:"id"`
	// DisplayName 是姓名。
	DisplayName string `json:"display_name"`
	// DeptName 是主部门名称，没有部门时为空。
	DeptName string `json:"dept_name"`
	// Title 是在主部门的职务，没有填时为空。
	Title string `json:"title"`
}

// AdminDept 是后台看到的一个部门。
type AdminDept struct {
	// ID 是部门 ID。
	ID int64 `json:"id"`
	// ParentID 是上级部门 ID；根部门（“本单位”）为 null。
	ParentID *int64 `json:"parent_id"`
	// Name 是部门名称。
	Name string `json:"name"`
	// Code 是部门编号，例如 D-0102，可空。
	Code string `json:"code,omitempty"`
	// Sort 是同级部门里的排序，小的在前。
	Sort int `json:"sort"`
	// Leaders 是部门领导，第一个是部门负责人；没有维护时为空列表。
	Leaders []UserRef `json:"leaders"`
	// Admins 是部门管理员。
	Admins []AdminUserRef `json:"admins"`
	// MemberCount 是直属本部门、账号未禁用的人数。
	MemberCount int `json:"member_count"`
	// TotalCount 是本部门及全部下级部门里账号未禁用的人数，一人多部门只算一次（也是部门群的人数）。
	TotalCount int `json:"total_count"`
}

// AdminDeptListResponse 是 GET /api/v1/admin/depts 的响应。
type AdminDeptListResponse struct {
	// Items 是部门，平铺，按 parent_id、sort 排列，客户端组成树。
	Items []AdminDept `json:"items"`
}

// AdminDeptCreateRequest 是 POST /api/v1/admin/depts 的请求。
type AdminDeptCreateRequest struct {
	// ParentID 是上级部门 ID，必填。
	ParentID int64 `json:"parent_id"`
	// Name 是部门名称，最多 32 字，同级不能重名。
	Name string `json:"name"`
	// Code 是部门编号，可空，填了不能与其他部门重复。
	Code string `json:"code,omitempty"`
	// LeaderIDs 是部门领导，第一个是部门负责人，可空。
	LeaderIDs []int64 `json:"leader_ids,omitempty"`
}

// AdminDeptUpdateRequest 是 PATCH /api/v1/admin/depts/{dept_id} 的请求，只改出现的字段。
type AdminDeptUpdateRequest struct {
	// ParentID 是新的上级部门（移动部门）；根部门不能移动。
	ParentID *int64 `json:"parent_id,omitempty"`
	// Name 是新名称。
	Name *string `json:"name,omitempty"`
	// Code 是新编号；传空字符串表示清空。
	Code *string `json:"code,omitempty"`
	// LeaderIDs 出现时整体替换部门领导；空列表表示清空，用指针区分没传和空列表。
	LeaderIDs *[]int64 `json:"leader_ids,omitempty"`
}

// AdminDeptSortRequest 是 POST /api/v1/admin/depts/sort 的请求：给同一上级下的全部部门排序。
type AdminDeptSortRequest struct {
	// ParentID 是上级部门 ID。
	ParentID int64 `json:"parent_id"`
	// DeptIDs 是该上级下全部直属部门的新顺序，必须一个不少、一个不多。
	DeptIDs []int64 `json:"dept_ids"`
}

// AdminDeptAdminsRequest 是 PUT /api/v1/admin/depts/{dept_id}/admins 的请求：整体替换部门管理员。
type AdminDeptAdminsRequest struct {
	// UserIDs 是新的部门管理员，必须是本部门的直属成员、账号正常；空列表表示不设。
	// 部门管理员同时是本部门部门群的群管理员。
	UserIDs []int64 `json:"user_ids"`
}

// AdminDeptNotEmptyDetails 是 dept_not_empty 的 details：挡住删除的各项数量，为 0 的不出现。
type AdminDeptNotEmptyDetails struct {
	// Members 是部门里的人数（含已禁用的账号）。
	Members int `json:"members,omitempty"`
	// Children 是下级部门数。
	Children int `json:"children,omitempty"`
	// PendingRegistrations 是申请加入本部门、还没审核的注册申请数。
	PendingRegistrations int `json:"pending_registrations,omitempty"`
	// VisibilityRules 是引用本部门的可见性规则数。
	VisibilityRules int `json:"visibility_rules,omitempty"`
	// SpaceEntries 是部门空间里的目录项数（含回收站）。
	SpaceEntries int `json:"space_entries,omitempty"`
}

// ---------------------------------------------------------------------------
// Excel 导入
// ---------------------------------------------------------------------------

// 导入状态（AdminImport.Status）。
const (
	AdminImportChecked   = "checked"   // 已校验，等管理员确认写入
	AdminImportImporting = "importing" // 正在写入
	AdminImportDone      = "done"      // 已导入
	AdminImportFailed    = "failed"    // 写入失败，已整体回滚
	AdminImportExpired   = "expired"   // 校验后 30 分钟没有确认，已作废
)

// 导入文件里的工作表（AdminImportIssue.Sheet）。
const (
	AdminSheetDepts = "depts" // 「部门」表
	AdminSheetUsers = "users" // 「人员」表
)

// 问题级别（AdminImportIssue.Level）。
const (
	AdminIssueError   = "error"   // 有错误，这一行不导入
	AdminIssueConfirm = "confirm" // 需确认，这一行默认跳过
)

// 问题类型（AdminImportIssue.Code）。
const (
	AdminIssueRequired         = "required"           // error：必填列为空
	AdminIssueInvalid          = "invalid"            // error：格式不对，如手机号、邮箱、日期
	AdminIssueTooLong          = "too_long"           // error：超过长度上限
	AdminIssueDuplicateInFile  = "duplicate_in_file"  // error：文件里有重复的工号、邮箱或部门路径
	AdminIssueEmployeeNoExists = "employee_no_exists" // error：工号已有账号或待审核的注册申请
	AdminIssueEmailExists      = "email_exists"       // error：邮箱与已有人员相同（不区分大小写）
	AdminIssueDeptNotFound     = "dept_not_found"     // confirm：部门不在组织里，也不在「部门」表里
	AdminIssuePhoneExists      = "phone_exists"       // confirm：手机号与已有人员相同
)

// AdminImportIssue 是校验报告里的一个问题。
type AdminImportIssue struct {
	// Sheet 是工作表：depts 或 users。
	Sheet string `json:"sheet"`
	// Row 是 Excel 里的行号（含表头行，与 Excel 显示的一致）。
	Row int `json:"row"`
	// Name 是这一行的姓名或部门路径，便于核对。
	Name string `json:"name"`
	// Column 是出问题的列名，例如“工号”。
	Column string `json:"column"`
	// Level 是级别：error 或 confirm。
	Level string `json:"level"`
	// Code 是问题类型。
	Code string `json:"code"`
	// Msg 是中文说明，例如“工号 IT0012 已存在（信息技术部 · 张伟）”。
	Msg string `json:"msg"`
}

// AdminImportResult 是写入完成后的结果。
type AdminImportResult struct {
	// CreatedDepts 是新建的部门数。
	CreatedDepts int `json:"created_depts"`
	// CreatedUsers 是新建的人员数。
	CreatedUsers int `json:"created_users"`
	// SkippedRows 是没有导入的人员行数（有错误、需确认，或确认时数据已变化）。
	SkippedRows int `json:"skipped_rows"`
	// LateIssues 是校验时没有问题、写入前重新校验才发现的问题，这些行没有导入；没有时不出现。
	LateIssues []AdminImportIssue `json:"late_issues,omitempty"`
	// FinishedAt 是完成时间。
	FinishedAt time.Time `json:"finished_at"`
	// PasswordsAvailable 为 true 表示初始密码清单还能下载（只能下载一次）。
	PasswordsAvailable bool `json:"passwords_available"`
	// PasswordsExpireAt 是初始密码清单的过期时间。
	PasswordsExpireAt *time.Time `json:"passwords_expire_at,omitempty"`
}

// AdminImport 是一次 Excel 导入：校验报告和写入结果。
type AdminImport struct {
	// ID 是导入 ID。
	ID int64 `json:"id"`
	// FileName 是上传的文件名。
	FileName string `json:"file_name"`
	// FileSize 是文件字节数。
	FileSize int64 `json:"file_size"`
	// Status 是状态：checked、importing、done、failed、expired。
	Status string `json:"status"`
	// DeptRows 是「部门」表的数据行数。
	DeptRows int `json:"dept_rows"`
	// NewDepts 是「部门」表里组织中还没有、确认后会新建的部门数。
	NewDepts int `json:"new_depts"`
	// UserRows 是「人员」表的数据行数。
	UserRows int `json:"user_rows"`
	// OKRows 是可以导入的人员行数。
	OKRows int `json:"ok_rows"`
	// ErrorRows 是有错误、不导入的人员行数。
	ErrorRows int `json:"error_rows"`
	// ConfirmRows 是需确认、默认跳过的人员行数。
	ConfirmRows int `json:"confirm_rows"`
	// Issues 是全部问题，按工作表、行号排列。
	Issues []AdminImportIssue `json:"issues"`
	// Result 是写入结果，只在 done 时出现。
	Result *AdminImportResult `json:"result,omitempty"`
	// Error 是写入失败的原因，只在 failed 时出现。
	Error string `json:"error,omitempty"`
	// CreatedAt 是上传时间。
	CreatedAt time.Time `json:"created_at"`
	// ExpiresAt 是校验结果的过期时间（上传后 30 分钟）；过期后不能再确认。
	ExpiresAt time.Time `json:"expires_at"`
}

// ---------------------------------------------------------------------------
// 注册审核
// ---------------------------------------------------------------------------

// AdminRegistration 是后台看到的一条注册申请；状态取值同 auth.go 的 AuthRegStatus 开头的常量。
type AdminRegistration struct {
	// ID 是申请 ID。
	ID int64 `json:"id"`
	// Version 是申请内容的版本，申请人每改一次加 1；通过、退回时原样带回。
	Version int `json:"version"`
	// Status 是状态：pending、approved、rejected。
	Status string `json:"status"`
	// Name 是姓名。
	Name string `json:"name"`
	// Username 是工号，即申请的登录账号。
	Username string `json:"username"`
	// Dept 是申请的部门。
	Dept DeptRef `json:"dept"`
	// Title 是职务，可空。
	Title string `json:"title,omitempty"`
	// Phone 是手机号。
	Phone string `json:"phone"`
	// Note 是申请说明，可空。
	Note string `json:"note,omitempty"`
	// Platform 是提交申请的终端类型，可空。
	Platform string `json:"platform,omitempty"`
	// IP 是提交时的来源 IP。
	IP string `json:"ip"`
	// SubmittedAt 是提交时间；重新提交后为最近一次。
	SubmittedAt time.Time `json:"submitted_at"`
	// Reviewer 是审核人，未审核为 null。
	Reviewer *UserRef `json:"reviewer"`
	// ReviewedAt 是审核时间，未审核为 null。
	ReviewedAt *time.Time `json:"reviewed_at"`
	// RejectReason 是退回原因，只在 rejected 且填写了原因时出现。
	RejectReason string `json:"reject_reason,omitempty"`
	// UserID 是通过后开通的账号，只在 approved 时出现。
	UserID int64 `json:"user_id,omitempty"`
}

// AdminRegistrationListRequest 是 GET /api/v1/admin/registrations 的查询参数。
type AdminRegistrationListRequest struct {
	// Status 是按状态筛选：pending、approved、rejected；不传表示全部。
	Status string `json:"status,omitempty" form:"status"`
	// Days 是已处理的申请只列最近几天的，默认 30；待审核的不受限制。
	Days int `json:"days,omitempty" form:"days"`
	// Page 是页码，从 1 开始，默认 1。
	Page int `json:"page,omitempty" form:"page"`
	// PageSize 是每页条数，默认 20，最大 100。
	PageSize int `json:"page_size,omitempty" form:"page_size"`
}

// AdminRegistrationListResponse 是注册申请列表：待审核的在前（按提交时间从早到晚），已处理的在后（按处理时间从新到旧）。
type AdminRegistrationListResponse struct {
	// Items 是本页申请。
	Items []AdminRegistration `json:"items"`
	// Total 是符合条件的总数。
	Total int `json:"total"`
	// PendingCount 是全部待审核的申请数，供“注册审核”页签上的数字。
	PendingCount int `json:"pending_count"`
}

// AdminRegistrationApproveRequest 是 POST /api/v1/admin/registrations/{reg_id}/approve 的请求。
type AdminRegistrationApproveRequest struct {
	// Version 是管理员看到的申请版本；和现在的不一致时返回 registration_reviewed。
	Version int `json:"version"`
}

// AdminRegistrationRejectRequest 是 POST /api/v1/admin/registrations/{reg_id}/reject 的请求。
type AdminRegistrationRejectRequest struct {
	// Version 同 AdminRegistrationApproveRequest。
	Version int `json:"version"`
	// Reason 是退回原因，最多 200 字，可空；申请人查询进度和登录时能看到。
	Reason string `json:"reason,omitempty"`
}

// ---------------------------------------------------------------------------
// 通讯录可见性
// ---------------------------------------------------------------------------

// 可见性规则类型（AdminVisibilityRule.Kind），对应 visibility_rules.kind。
const (
	AdminRuleDeptIsolation = "dept_isolation" // 部门隔离：两个部门互相看不到、不能发起单聊，含下级部门
	AdminRuleUserHidden    = "user_hidden"    // 人员隐藏：指定人员只对指定范围可见
)

// 资料字段的可见范围（AdminFieldVisibility.Scope）；字段取值见 org.go 的 OrgField 开头的常量。
const (
	AdminFieldScopeAll      = "all"       // 全员可见（默认）
	AdminFieldScopeSameDept = "same_dept" // 仅本部门：与该人同属至少一个部门的人可见
	AdminFieldScopeNobody   = "nobody"    // 不公开：只有本人可见
)

// AdminVisibilityRule 是一条通讯录可见性规则（默认全员可见之外的例外）。
type AdminVisibilityRule struct {
	// ID 是规则 ID。
	ID int64 `json:"id"`
	// Kind 是类型：dept_isolation 或 user_hidden。
	Kind string `json:"kind"`
	// Enabled 为 false 表示规则已停用，不生效。
	Enabled bool `json:"enabled"`
	// Depts 是互相隔离的两个部门，只在 dept_isolation 时出现。
	Depts []DeptRef `json:"depts,omitempty"`
	// HiddenUsers 是被隐藏的人员，只在 user_hidden 时出现。
	HiddenUsers []AdminUserRef `json:"hidden_users,omitempty"`
	// VisibleDepts 是能看到这些人员的部门（含下级部门），只在 user_hidden 时出现。
	VisibleDepts []DeptRef `json:"visible_depts,omitempty"`
	// VisibleUsers 是另外能看到这些人员的人，只在 user_hidden 时出现。
	VisibleUsers []AdminUserRef `json:"visible_users,omitempty"`
	// UpdatedAt 是最后修改时间。
	UpdatedAt time.Time `json:"updated_at"`
}

// AdminVisibilityRuleListResponse 是 GET /api/v1/admin/visibility/rules 的响应。
type AdminVisibilityRuleListResponse struct {
	// Items 是全部规则，按创建时间排列。
	Items []AdminVisibilityRule `json:"items"`
}

// AdminVisibilityRuleCreateRequest 是 POST /api/v1/admin/visibility/rules 的请求。
type AdminVisibilityRuleCreateRequest struct {
	// Kind 是类型：dept_isolation 或 user_hidden。
	Kind string `json:"kind"`
	// Enabled 是否启用，默认 true。
	Enabled *bool `json:"enabled,omitempty"`
	// DeptIDs 是互相隔离的两个部门，dept_isolation 时必填且正好 2 个、互不包含。
	DeptIDs []int64 `json:"dept_ids,omitempty"`
	// HiddenUserIDs 是被隐藏的人员，user_hidden 时必填，最多 50 人。
	HiddenUserIDs []int64 `json:"hidden_user_ids,omitempty"`
	// VisibleDeptIDs 是能看到他们的部门，user_hidden 时与 VisibleUserIDs 至少填一项。
	VisibleDeptIDs []int64 `json:"visible_dept_ids,omitempty"`
	// VisibleUserIDs 是另外能看到他们的人，最多 200 人。
	VisibleUserIDs []int64 `json:"visible_user_ids,omitempty"`
}

// AdminVisibilityRuleUpdateRequest 是 PATCH /api/v1/admin/visibility/rules/{rule_id} 的请求，只改出现的字段；类型不能改。
type AdminVisibilityRuleUpdateRequest struct {
	// Enabled 是启用或停用。
	Enabled *bool `json:"enabled,omitempty"`
	// DeptIDs 出现时整体替换，只用于 dept_isolation。
	DeptIDs *[]int64 `json:"dept_ids,omitempty"`
	// HiddenUserIDs 出现时整体替换，只用于 user_hidden。
	HiddenUserIDs *[]int64 `json:"hidden_user_ids,omitempty"`
	// VisibleDeptIDs 出现时整体替换，只用于 user_hidden。
	VisibleDeptIDs *[]int64 `json:"visible_dept_ids,omitempty"`
	// VisibleUserIDs 出现时整体替换，只用于 user_hidden。
	VisibleUserIDs *[]int64 `json:"visible_user_ids,omitempty"`
}

// AdminVisibilityPreviewRequest 是 GET /api/v1/admin/visibility/preview 的查询参数。
type AdminVisibilityPreviewRequest struct {
	// UserID 是要预览的人。
	UserID int64 `json:"user_id" form:"user_id"`
}

// AdminVisibilityPreview 是规则预览：按当前启用的规则，此人在通讯录里能看到谁、能联系谁。
type AdminVisibilityPreview struct {
	// User 是被预览的人。
	User UserRef `json:"user"`
	// VisibleCount 是他能看到的人数（不含本人，不含已禁用账号）。
	VisibleCount int `json:"visible_count"`
	// HiddenUsers 是他看不到的人。
	HiddenUsers []UserRef `json:"hidden_users"`
	// NoChatUsers 是他不能主动发起单聊的人。
	NoChatUsers []UserRef `json:"no_chat_users"`
	// MatchedRuleIDs 是对他生效的规则。
	MatchedRuleIDs []int64 `json:"matched_rule_ids"`
}

// AdminFieldVisibility 是一个资料字段的可见范围。
type AdminFieldVisibility struct {
	// Field 是字段：phone、extension、office。
	Field string `json:"field"`
	// Scope 是可见范围：all、same_dept、nobody。
	Scope string `json:"scope"`
}

// AdminFieldOverride 是对个别人单独设的字段可见范围，优先于全员的设置。
type AdminFieldOverride struct {
	// UserID 是被单独设置的人。
	UserID int64 `json:"user_id"`
	// DisplayName 是此人的姓名，只在响应里出现。
	DisplayName string `json:"display_name,omitempty"`
	// Field 是字段：phone、extension、office。
	Field string `json:"field"`
	// Scope 是可见范围：all、same_dept、nobody。
	Scope string `json:"scope"`
}

// AdminFieldVisibilityList 是 GET、PUT /api/v1/admin/visibility/fields 的请求和响应。
type AdminFieldVisibilityList struct {
	// Items 是每个字段对全员的可见范围；PUT 时必须列出全部字段。
	Items []AdminFieldVisibility `json:"items"`
	// Overrides 是对个别人的单独设置，最多 200 条；PUT 时整体替换，空列表表示没有。
	Overrides []AdminFieldOverride `json:"overrides"`
}

// ---------------------------------------------------------------------------
// 终端管控
// ---------------------------------------------------------------------------

// 远程擦除的进度（AdminDevice.Wipe）。
const (
	AdminWipePending   = "pending"   // 已下达，终端还没连上服务器
	AdminWipeDelivered = "delivered" // 已送达终端
)

// 终端列表的范围（AdminDeviceListRequest.Status）。
const (
	AdminDeviceListOnline    = "online"     // 只列现在有连接的终端（默认）
	AdminDeviceListAll       = "all"        // 列出登录状态有效的全部终端，含离线的
	AdminDeviceListLoggedOut = "logged_out" // 只列登录已经失效、上面可能还有本地数据的桌面端和手机端，远程擦除已经送达的除外
)

// AdminDevice 是后台看到的一个终端。
type AdminDevice struct {
	// ID 是设备 ID。
	ID string `json:"id"`
	// User 是终端所属的人。
	User UserRef `json:"user"`
	// Username 是此人的工号，用来区分同名的人。
	Username string `json:"username"`
	// Platform 是终端类型：windows、web、android、harmony。
	Platform string `json:"platform"`
	// Name 是登录时上报的终端名称，例如计算机名、浏览器名。
	Name string `json:"name,omitempty"`
	// IP 是最近一次登录或建连的来源 IP。
	IP string `json:"ip,omitempty"`
	// ClientVersion 是最近一次建连时上报的客户端版本。
	ClientVersion string `json:"client_version,omitempty"`
	// Outdated 为 true 表示版本低于该端当前发布的版本（见 docs/api/http/client.md）。
	Outdated bool `json:"outdated"`
	// Online 为 true 表示现在有 WebSocket 连接。
	Online bool `json:"online"`
	// LoggedInAt 是本次登录的时间；登录已经失效的，是最近一次登录的时间。
	LoggedInAt time.Time `json:"logged_in_at"`
	// LastSeenAt 是最近一次在线的时间，从未建连为 null。
	LastSeenAt *time.Time `json:"last_seen_at"`
	// Wipe 是远程擦除的进度：pending、delivered；没下达过时不出现。
	Wipe string `json:"wipe,omitempty"`
	// Current 为 true 表示是发起本次请求的终端。
	Current bool `json:"current"`
}

// AdminDeviceListRequest 是 GET /api/v1/admin/devices 的查询参数。
type AdminDeviceListRequest struct {
	// Platform 是按终端类型筛选。
	Platform string `json:"platform,omitempty" form:"platform"`
	// Status 是范围：online（默认）、all 或 logged_out。
	Status string `json:"status,omitempty" form:"status"`
	// UserID 是只看某人的终端。
	UserID int64 `json:"user_id,omitempty" form:"user_id"`
	// Q 是在姓名、工号、终端名称、IP 里查找的片段。
	Q string `json:"q,omitempty" form:"q"`
	// Page 是页码，从 1 开始，默认 1。
	Page int `json:"page,omitempty" form:"page"`
	// PageSize 是每页条数，默认 20，最大 100。
	PageSize int `json:"page_size,omitempty" form:"page_size"`
}

// AdminDeviceListResponse 是 GET /api/v1/admin/devices 的响应，按登录时间从新到旧；status 为 logged_out 时按最近在线从新到旧。
type AdminDeviceListResponse struct {
	// Items 是本页终端。
	Items []AdminDevice `json:"items"`
	// Total 是符合条件的终端总数。
	Total int `json:"total"`
	// OnlineDevices 是全部在线终端数（不受筛选影响）。
	OnlineDevices int `json:"online_devices"`
	// OnlineUsers 是全部在线人数（不受筛选影响）。
	OnlineUsers int `json:"online_users"`
}

// AdminDeviceWipeResponse 是 POST /api/v1/admin/devices/{device_id}/wipe 的响应（202）。
type AdminDeviceWipeResponse struct {
	// Wipe 是擦除进度：pending 或 delivered，见 AdminWipe 开头的常量。
	Wipe string `json:"wipe"`
}

// AdminDeviceWipeEvent 是 event.push 里 kind 为 device_wipe 的 d：清除本机的本地数据后回到登录页。
// 服务端推送后以关闭码 4003 断开，客户端不重连。
type AdminDeviceWipeEvent struct {
	// Kind 固定为 device_wipe。
	Kind string `json:"kind"`
	// DeviceID 是要擦除的设备 ID，客户端核对是本机后执行。
	DeviceID string `json:"device_id"`
	// Msg 是展示给用户的中文提示。
	Msg string `json:"msg"`
}

// AdminDeviceWipedDetails 是 device_wiped 的 details。
type AdminDeviceWipedDetails struct {
	// DeviceID 是已被擦除的设备 ID。
	DeviceID string `json:"device_id"`
}

// ---------------------------------------------------------------------------
// 登录限制与密码策略
// ---------------------------------------------------------------------------

// AdminPasswordPolicy 是密码策略和失败锁定的设置；规则名同 auth.go 的 AuthPwRule 开头的常量。
type AdminPasswordPolicy struct {
	// MinLength 是最短长度，8–32。
	MinLength int `json:"min_length"`
	// Rules 是除长度外启用的规则：upper_lower、digit、char_classes、not_username。
	Rules []string `json:"rules"`
	// MinCharClasses 是 char_classes 要求的类数（2–4），只在启用 char_classes 时有效。
	MinCharClasses int `json:"min_char_classes,omitempty"`
	// LockThreshold 是连续输错几次后锁定，3–10。
	LockThreshold int `json:"lock_threshold"`
	// LockDuration 是锁定时长，秒，300–86400。
	LockDuration int `json:"lock_duration"`
	// ForceChangeAfterReset 为 true 表示管理员新建账号或重置密码后，用户首次登录须先改密码。
	ForceChangeAfterReset bool `json:"force_change_after_reset"`
}

// AdminLoginSettings 是登录限制与密码策略，GET 返回、PUT 整体替换。
type AdminLoginSettings struct {
	// IPAllowlist 是允许登录的 IP 段（CIDR 或单个地址），最多 100 条；空列表表示不限制。
	IPAllowlist []string `json:"ip_allowlist"`
	// DeviceLimits 是每类终端的数量上限（windows、web、mobile 各一项，1–5）。
	DeviceLimits []AuthDeviceLimit `json:"device_limits"`
	// OnExceed 是超出上限时的处理：kick_oldest 或 reject。
	OnExceed string `json:"on_exceed"`
	// Password 是密码策略和失败锁定。
	Password AdminPasswordPolicy `json:"password"`
}

// AdminLoginSettingsResponse 是 GET、PUT /api/v1/admin/settings/login 的响应。
type AdminLoginSettingsResponse struct {
	// Settings 是当前设置。
	Settings AdminLoginSettings `json:"settings"`
	// Defaults 是默认值，供“恢复默认”。
	Defaults AdminLoginSettings `json:"defaults"`
}

// ---------------------------------------------------------------------------
// 消息与文件设置
// ---------------------------------------------------------------------------

// 文件类型限制方式（AdminMessageSettings.TypeRule），与 docs/api/http/files.md 的 type_rule 相同。
const (
	AdminTypeRuleBlacklist = "blacklist" // 只禁止列出的扩展名（默认，空名单即不限制）
	AdminTypeRuleWhitelist = "whitelist" // 只允许列出的扩展名
)

// AdminRetention 是一类数据的保留期限。
type AdminRetention struct {
	// Enabled 为 false 表示不清理（默认）。
	Enabled bool `json:"enabled"`
	// KeepYears 是保留几年，1–30；开启时消息默认 3 年、文件默认 5 年。
	KeepYears int `json:"keep_years"`
}

// AdminMessageSettings 是消息与文件设置，GET 返回、PUT 整体替换。
type AdminMessageSettings struct {
	// RecallWindow 是发送者撤回自己消息的时限，秒，60–86400 且为 60 的整数倍，默认 120。
	RecallWindow int `json:"recall_window"`
	// GroupMaxMembers 是群成员上限（含群主），50–1000，默认 500；调低后已超过的群不能再加人，部门群不受限制。
	GroupMaxMembers int `json:"group_max_members"`
	// MaxFileSize 是单文件大小上限，字节，聊天和文件库共用，1 MB–4 GB，默认 4 GB。
	MaxFileSize int64 `json:"max_file_size"`
	// TypeRule 是文件类型限制方式：blacklist 或 whitelist。
	TypeRule string `json:"type_rule"`
	// Extensions 是名单里的扩展名，小写、不带点，最多 200 个。
	Extensions []string `json:"extensions"`
	// DeptSpaceQuota 是部门空间的默认容量，字节，新部门建空间时使用。
	DeptSpaceQuota int64 `json:"dept_space_quota"`
	// GroupSpaceQuota 是群空间的默认容量，字节，群主开启群空间时使用。
	GroupSpaceQuota int64 `json:"group_space_quota"`
	// PersonalSpaceQuota 是个人空间的默认容量，字节，默认 5 GB，每人首次使用个人空间时按它建立。
	PersonalSpaceQuota int64 `json:"personal_space_quota"`
	// TrashKeepDays 是文件库回收站保留天数，1–365，默认 30。
	TrashKeepDays int `json:"trash_keep_days"`
	// MessageRetention 是聊天消息的保留期限，按消息时间计算。
	MessageRetention AdminRetention `json:"message_retention"`
	// FileRetention 是聊天文件的保留期限，按上传时间计算；文件库、公告附件、头像和收藏的表情不清理。
	FileRetention AdminRetention `json:"file_retention"`
	// AuditLogKeepMonths 是操作日志保留几个月：0 表示不清理（默认），否则不少于 6。
	AuditLogKeepMonths int `json:"audit_log_keep_months"`
}

// AdminMessageSettingsResponse 是 GET、PUT /api/v1/admin/settings/messages 的响应。
type AdminMessageSettingsResponse struct {
	// Settings 是当前设置。
	Settings AdminMessageSettings `json:"settings"`
	// Defaults 是默认值，供“恢复默认”。
	Defaults AdminMessageSettings `json:"defaults"`
}

// AdminRetentionPreviewRequest 是 GET /api/v1/admin/retention/preview 的查询参数；两项至少填一项。
type AdminRetentionPreviewRequest struct {
	// MessageKeepYears 是拟设的消息保留年数。
	MessageKeepYears int `json:"message_keep_years,omitempty" form:"message_keep_years"`
	// FileKeepYears 是拟设的文件保留年数。
	FileKeepYears int `json:"file_keep_years,omitempty" form:"file_keep_years"`
}

// AdminRetentionPreview 是按拟设期限，下一次清理会删除多少数据。
type AdminRetentionPreview struct {
	// RunAt 是下一次清理的时间（每天 01:00）。
	RunAt time.Time `json:"run_at"`
	// MessagesBefore 是消息的截止时间，早于它的消息会被删除；没填消息年数时为 null。
	MessagesBefore *time.Time `json:"messages_before"`
	// MessageCount 是会删除的消息条数。
	MessageCount int64 `json:"message_count"`
	// FilesBefore 是聊天文件的截止时间；没填文件年数时为 null。
	FilesBefore *time.Time `json:"files_before"`
	// FileCount 是会删除的聊天文件记录数（文件库、公告附件等不计）。
	FileCount int64 `json:"file_count"`
	// FileBytes 是这些文件的总字节数（去重前，实际释放的空间可能更少）。
	FileBytes int64 `json:"file_bytes"`
}
