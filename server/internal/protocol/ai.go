package protocol

import "time"

// AI 助手的帧、接口请求响应和消息字段，含义、规则和示例见 docs/api/http/ai.md。
// 帧类型常量 FrameAIDelta 在 frame_types.go；Message.AI 的类型 AIMessageMeta 在本文件。

// ---------------------------------------------------------------------------
// 枚举
// ---------------------------------------------------------------------------

// AI 能力（ai_routes.feature），也用于任务、用量统计和公网留存。
const (
	AIFeatureChat    = "chat"    // 对话助手：AI 助手会话里的对话、群里 @AI 助手
	AIFeatureSummary = "summary" // 会话总结：总结未读、总结今天
	AIFeatureWriting = "writing" // 写作辅助：改写、润色、缩写、扩写、翻译、回复建议、公告起草与润色
	AIFeatureKB      = "kb"      // 知识库问答：AI 助手会话的知识库模式、文件库里“问这个文件”
)

// AI 任务状态（AIDelta.State、AITask.State）。
// 结束值 done、stopped、error 同时用作 AIMessageMeta.Finish。
const (
	AITaskQueued    = "queued"    // 排队中，queue_pos 是排队位置
	AITaskStreaming = "streaming" // 生成中
	AITaskDone      = "done"      // 正常结束
	AITaskStopped   = "stopped"   // 用户停止生成，已生成的部分保留
	AITaskError     = "error"     // 出错结束，已生成的部分保留
)

// 写作辅助的动作（AIWritingRequest.Action）。
const (
	AIWriteRewrite   = "rewrite"   // 改写
	AIWritePolish    = "polish"    // 润色
	AIWriteShorten   = "shorten"   // 缩写
	AIWriteExpand    = "expand"    // 扩写
	AIWriteTranslate = "translate" // 翻译，目标语言见 target_lang
	AIWriteReply     = "reply"     // 回复建议，附带该会话最近 10 条消息
	AIWriteDraft     = "draft"     // 起草，只用于公告编辑器
)

// 写作辅助的场景（AIWritingRequest.Scene）。
const (
	AIWriteSceneChat   = "chat"   // 聊天输入框
	AIWriteSceneNotice = "notice" // 公告编辑器
)

// 翻译的目标语言（AIWritingRequest.TargetLang）。
const (
	AILangZH = "zh" // 中文
	AILangEN = "en" // 英文
)

// 会话总结的范围（AISummaryRequest.Range）。
const (
	AISummaryUnread = "unread" // 总结未读：本人已读位置之后的消息
	AISummaryToday  = "today"  // 总结今天：北京时间当天 0 点起的消息
)

// AI 不可用的原因（AIStatusResponse.Reason、AIFeatureStatus.Reason、错误 ai_unavailable 的 details.reason）。
const (
	AIReasonNotConfigured = "not_configured" // 没有配置可用的模型（内网平台未配置，公网未开启）
	AIReasonNotAllowed    = "not_allowed"    // 只配置了公网模型，但公网未开启或未对本人所在部门开放
	AIReasonProviderDown  = "provider_down"  // 首选和备选模型服务都不可用
	AIReasonQuotaExceeded = "quota_exceeded" // 本人今天的额度已用完
)

// 模型提供方类型（ai_providers.kind）。
const (
	AIProviderIntranet = "intranet" // 单位内网模型平台
	AIProviderPublic   = "public"   // 第三方公网模型服务
)

// 模型提供方状态（AIProvider.Status、AIProviderMetrics.Status）。
const (
	AIProviderStatusOK            = "ok"             // 正常
	AIProviderStatusDown          = "down"           // 最近调用连续失败，暂时不用
	AIProviderStatusDisabled      = "disabled"       // 管理员已停用
	AIProviderStatusNotConfigured = "not_configured" // 地址或模型没填全
	AIProviderStatusPublicOff     = "public_off"     // 公网提供方，但公网总开关关闭，不会发出任何请求
)

// 超出并发时的处理方式（AISettings.OnOverload）。
const (
	AIOverloadQueue    = "queue"    // 在首选模型排队，界面显示排队位置；首选不可用时才切备选
	AIOverloadFallback = "fallback" // 首选满了先切到备选；备选也满时在首选排队
)

// 公网开放范围（AIRoute.PublicScope）。
const (
	AIPublicScopeAll   = "all"   // 全员
	AIPublicScopeDepts = "depts" // 只对 public_dept_ids 里的部门（含下级部门）开放
)

// 公网脱敏规则（AIRedactionRule.Kind），V1 全部固定开启。
const (
	AIRedactPhone      = "phone"       // 手机号
	AIRedactIDCard     = "id_card"     // 身份证号
	AIRedactBankCard   = "bank_card"   // 银行卡号
	AIRedactEmail      = "email"       // 邮箱
	AIRedactIntranetIP = "intranet_ip" // 内网 IP
)

// 知识库索引状态（ai_index_jobs.status；AIKBJob.Status）。
const (
	AIKBPending = "pending" // 排队或解析中
	AIKBDone    = "done"    // 已入库
	AIKBFailed  = "failed"  // 失败，可重试
	AIKBSkipped = "skipped" // 不入库，原因见 skip_reason
)

// 知识库不入库的原因（AIKBJob.SkipReason）。
const (
	AIKBSkipUnsupported = "unsupported" // 类型不在索引范围（压缩包、图片、音视频等）
	AIKBSkipEncrypted   = "encrypted"   // 文件有密码，无法抽取文字
	AIKBSkipNoText      = "no_text"     // 抽取不到文字，例如扫描件（V1 不做文字识别）
)

// 用量统计的分组方式（AIUsageQuery.GroupBy）。
const (
	AIUsageByUser    = "user"    // 按人
	AIUsageByDept    = "dept"    // 按部门（用户的主部门）
	AIUsageByFeature = "feature" // 按能力
	AIUsageByModel   = "model"   // 按模型
)

// 一次模型调用的结果（ai_usage.status；AICall.Status、AIPublicLog.Status）。
const (
	AICallOK      = "ok"      // 成功
	AICallError   = "error"   // 失败或超时
	AICallStopped = "stopped" // 用户停止生成
	AICallBlocked = "blocked" // 命中敏感词，没有发出
)

// 公网留存里一条提示词的角色（AIChatTurn.Role），与 OpenAI 兼容接口一致。
const (
	AIRoleSystem    = "system"    // 系统指令
	AIRoleUser      = "user"      // 用户提问及带入的消息、文档片段
	AIRoleAssistant = "assistant" // 模型此前的回答
)

// AI 模块的错误码，HTTP 状态和含义见 docs/api/http/ai.md「错误码」。
const (
	CodeAIUnavailable           = "ai_unavailable"             // 503 AI 暂不可用：没配置模型、未对本人开放或模型服务都不可用
	CodeAIQuotaExceeded         = "ai_quota_exceeded"          // 429 本人今天的 token 额度已用完
	CodeAISensitiveBlocked      = "ai_sensitive_blocked"       // 400 内容命中敏感词不能发往公网，且没有可用的内网模型
	CodeAIQueueFull             = "ai_queue_full"              // 503 排队人数已满
	CodeAINoContent             = "ai_no_content"              // 400 没有可总结或可参考的消息
	CodeAIKBNotIndexed          = "ai_kb_not_indexed"          // 409 问这个文件时，该文件不在知识库里
	CodeAIPublicConfirmRequired = "ai_public_confirm_required" // 400 开启公网缺少二次确认或批准文号
	CodeAIPublicDisabled        = "ai_public_disabled"         // 409 公网总开关关闭时不能测试公网提供方
	CodeAIProviderInUse         = "ai_provider_in_use"         // 409 提供方还被能力路由引用，不能删除
)

// ---------------------------------------------------------------------------
// 消息上的 AI 字段（Message.AI）
// ---------------------------------------------------------------------------

// AIMessageMeta 是 Message.AI：AI 生成内容的附加信息。
// 出现在 AI 助手的回答（sender_kind=app）和用户经 POST /api/v1/ai/forward 转发的 AI 内容（sender_kind=user）上；
// 客户端据此显示“由 AI 生成，仅供参考”、实际使用的模型和出处。
type AIMessageMeta struct {
	// TaskID 是生成这条内容的任务 ID，与 ai.delta 的 task_id 对应。
	TaskID string `json:"task_id"`
	// Feature 是能力：chat、kb；转发的总结为 summary；不写入会话的写作结果为 writing。
	Feature string `json:"feature"`
	// Model 是实际使用的模型。
	Model AIModelUsed `json:"model"`
	// Finish 是结束方式：done；stopped（用户停止）和 error（出错中断）时只保存了已生成的部分。
	Finish string `json:"finish"`
	// ReplyTo 是这条回答对应的提问；转发的副本没有。
	ReplyTo *AIReplyTo `json:"reply_to,omitempty"`
	// ContextMsgCount 是群里提问时参考的本群消息条数（不含提问本身），界面显示“参考了本群最近 20 条消息”。
	ContextMsgCount int `json:"context_msg_count,omitempty"`
	// KB 是知识库问答的检索范围和结果，只在 feature 为 kb 时出现。
	KB *AIKBMeta `json:"kb,omitempty"`
	// Sources 是知识库问答的出处，按编号排列；只列回答里引用到的。
	Sources []AISource `json:"sources,omitempty"`
	// Summary 是会话总结的范围，只在 feature 为 summary 时出现。
	Summary *AISummaryMeta `json:"summary,omitempty"`
	// Forwarded 为 true 表示这是用户转发的 AI 内容，发送者是转发人。
	Forwarded bool `json:"forwarded,omitempty"`
}

// AIModelUsed 是一次生成实际使用的模型，界面按它标明模型来源。
type AIModelUsed struct {
	// Name 是模型名，例如 deepseek-chat。
	Name string `json:"name"`
	// Provider 是提供方名称，例如“单位大模型平台”“DeepSeek”。
	Provider string `json:"provider"`
	// IsPublic 为 true 表示第三方公网模型。
	IsPublic bool `json:"is_public"`
	// Fallback 为 true 表示首选模型不可用或繁忙，用了备选模型。
	Fallback bool `json:"fallback,omitempty"`
}

// AIReplyTo 是 AI 回答对应的提问消息。
type AIReplyTo struct {
	// MsgID 是提问消息的 ID。
	MsgID string `json:"msg_id"`
	// Seq 是提问消息的序号，客户端据此跳转。
	Seq int64 `json:"seq"`
	// SenderID 是提问人的用户 ID；群里的回答据此提醒提问人。
	SenderID int64 `json:"sender_id"`
}

// AIKBMeta 是知识库问答的检索范围和结果。
type AIKBMeta struct {
	// SpaceIDs 是提问时指定的空间；为空表示检索本人有权限的全部空间。
	SpaceIDs []int64 `json:"space_ids,omitempty"`
	// SpaceCount 是实际检索的空间数，界面显示“检索范围：你有权限的 4 个空间”。
	SpaceCount int `json:"space_count"`
	// FileID 不为 0 表示只就这个文件提问（问这个文件）。
	FileID int64 `json:"file_id,omitempty"`
	// NoAnswer 为 true 表示文件库里没有找到依据，回答固定为“文件库里没有找到相关内容”。
	NoAnswer bool `json:"no_answer,omitempty"`
}

// AISource 是知识库回答的一个出处。点击后按 file_id 打开预览，打开时照常校验权限。
type AISource struct {
	// No 是出处编号，与回答正文里的 [1]、[2] 对应。
	No int `json:"no"`
	// FileID 是文件 ID，见 docs/api/http/files.md。
	FileID int64 `json:"file_id"`
	// FileName 是文件名。
	FileName string `json:"file_name"`
	// SpaceID 是文件所在的文件库空间。
	SpaceID int64 `json:"space_id"`
	// SpaceName 是空间名称，例如“综合办公室空间”。
	SpaceName string `json:"space_name"`
	// Page 是页码，从 1 开始；纯文本等没有页码的文件为 0 且不输出。
	Page int `json:"page,omitempty"`
	// Snippet 是被引用片段的摘录，最多 120 字。
	Snippet string `json:"snippet"`
}

// AISummaryMeta 是会话总结的范围。
type AISummaryMeta struct {
	// Range 是总结范围：unread 或 today。
	Range string `json:"range"`
	// ConvID 是被总结的会话。
	ConvID int64 `json:"conv_id"`
	// MsgCount 是实际总结的消息条数，界面显示“未读消息总结（48 条）”。
	MsgCount int `json:"msg_count"`
	// Truncated 为 true 表示范围内的消息超过上限，只总结了最近的部分。
	Truncated bool `json:"truncated,omitempty"`
}

// ---------------------------------------------------------------------------
// ai.delta 帧与任务
// ---------------------------------------------------------------------------

// AIDelta 是 ai.delta 帧的 d：AI 输出的增量，以及排队、结束、出错的状态。
type AIDelta struct {
	// TaskID 是任务 ID。
	TaskID string `json:"task_id"`
	// Feature 是能力：chat、summary、writing、kb。
	Feature string `json:"feature"`
	// Action 是写作辅助的动作，只在 feature 为 writing 时出现。
	Action string `json:"action,omitempty"`
	// ConvID 是任务所属的会话：对话和知识库问答是回答写入的会话，总结是被总结的会话，回复建议是所在会话；其余为 0。
	ConvID int64 `json:"conv_id,omitempty"`
	// ReplyTo 是对应的提问消息，只在排队帧和开始帧（chunk_no 为 0）里给出。
	ReplyTo *AIReplyTo `json:"reply_to,omitempty"`
	// MsgID 是回答结束后写入会话的正式消息 ID；只有回答要写入会话的任务才有，开始生成时就分配。
	MsgID string `json:"msg_id,omitempty"`
	// State 是任务状态：queued、streaming、done、stopped、error。
	State string `json:"state"`
	// QueuePos 是排队位置，1 表示下一个；只在 queued 时出现。
	QueuePos int `json:"queue_pos,omitempty"`
	// ChunkNo 是片段序号：开始帧为 0，之后每个文本片段加 1；结束帧给出最后一个片段的序号。
	ChunkNo int `json:"chunk_no"`
	// Text 是本片段新增的文本，客户端按 chunk_no 顺序拼接。
	Text string `json:"text,omitempty"`
	// Model 是实际使用的模型，只在开始帧里给出。
	Model *AIModelUsed `json:"model,omitempty"`
	// Err 是出错原因，只在 error 时出现。
	Err *Error `json:"err,omitempty"`
	// Result 是完整结果，只在不写入会话的任务（总结、写作、问这个文件）的结束帧里给出。
	Result *AITaskResult `json:"result,omitempty"`
	// QuotaUsedPct 是本人今天已用额度的百分比，在结束帧里给出，界面据此更新“今日额度 已用 12%”。
	QuotaUsedPct *int `json:"quota_used_pct,omitempty"`
}

// AITaskResult 是不写入会话的任务的完整结果。
type AITaskResult struct {
	// Text 是完整文本：总结和写作结果是纯文本，知识库回答是 Markdown。
	Text string `json:"text"`
	// AI 是结果的附加信息，结构同 Message.ai。
	AI AIMessageMeta `json:"ai"`
}

// AITaskStarted 是发起 AI 任务的接口的响应。
type AITaskStarted struct {
	// TaskID 是任务 ID，之后的 ai.delta、停止、查询都用它。
	TaskID string `json:"task_id"`
	// State 是当前状态：queued 或 streaming。
	State string `json:"state"`
	// QueuePos 是排队位置，只在 queued 时出现。
	QueuePos int `json:"queue_pos,omitempty"`
	// Question 是写入 AI 助手会话的提问消息，只有在 AI 助手会话里发起的知识库问答才有。
	Question *Message `json:"question,omitempty"`
}

// AITask 是 GET /api/v1/ai/tasks/{task_id} 的响应：任务当前的状态和已生成的全部文本。
// 客户端发现 ai.delta 的 chunk_no 不连续、或断线重连后，用它补齐。
type AITask struct {
	// TaskID 是任务 ID。
	TaskID string `json:"task_id"`
	// Feature 是能力。
	Feature string `json:"feature"`
	// Action 是写作辅助的动作。
	Action string `json:"action,omitempty"`
	// ConvID 是任务所属的会话，含义同 AIDelta.ConvID。
	ConvID int64 `json:"conv_id,omitempty"`
	// ReplyTo 是对应的提问消息。
	ReplyTo *AIReplyTo `json:"reply_to,omitempty"`
	// MsgID 是正式消息的 ID，只有回答要写入会话的任务才有。
	MsgID string `json:"msg_id,omitempty"`
	// State 是任务状态。
	State string `json:"state"`
	// QueuePos 是排队位置，只在 queued 时出现。
	QueuePos int `json:"queue_pos,omitempty"`
	// ChunkNo 是已推送的最后一个片段的序号。
	ChunkNo int `json:"chunk_no"`
	// Text 是到目前为止生成的全部文本。
	Text string `json:"text"`
	// Model 是实际使用的模型，开始生成后才有。
	Model *AIModelUsed `json:"model,omitempty"`
	// Err 是出错原因，只在 error 时出现。
	Err *Error `json:"err,omitempty"`
	// AI 是结果的附加信息（出处、总结范围等），任务结束后才有。
	AI *AIMessageMeta `json:"ai,omitempty"`
	// CreatedAt 是任务建立时间。
	CreatedAt time.Time `json:"created_at"`
	// FinishedAt 是结束时间，未结束为 null。
	FinishedAt *time.Time `json:"finished_at"`
}

// ---------------------------------------------------------------------------
// 用户接口：/api/v1/ai
// ---------------------------------------------------------------------------

// AIStatusResponse 是 GET /api/v1/ai/status 的响应：本人能否使用 AI、额度和 AI 助手会话。
type AIStatusResponse struct {
	// Available 为 true 表示至少有一项能力可用。
	Available bool `json:"available"`
	// Reason 是全部能力都不可用时的原因：not_configured、not_allowed、provider_down、quota_exceeded。
	Reason string `json:"reason,omitempty"`
	// Msg 是全部能力都不可用时展示给用户的提示。
	Msg string `json:"msg,omitempty"`
	// AppID 是“AI 助手”内置应用的 ID，应用信息见 docs/api/http/apps.md。
	AppID int64 `json:"app_id"`
	// ConvID 是本人的 AI 助手会话；还没建立时为 null，进入时调 POST /api/v1/ai/conv。
	ConvID *int64 `json:"conv_id"`
	// Features 是四项能力各自的状态，固定按 chat、summary、writing、kb 的顺序。
	Features []AIFeatureStatus `json:"features"`
	// Quota 是本人今天的额度。
	Quota AIQuota `json:"quota"`
	// KBSpaceCount 是本人有权限、知识库问答会检索的空间数。
	KBSpaceCount int `json:"kb_space_count"`
	// ContextRounds 是 AI 助手会话带入的上下文轮数（10 或 20）。
	ContextRounds int `json:"context_rounds"`
}

// AIFeatureStatus 是一项能力对本人的状态。
type AIFeatureStatus struct {
	// Feature 是能力：chat、summary、writing、kb。
	Feature string `json:"feature"`
	// Available 为 true 表示本人可以使用。
	Available bool `json:"available"`
	// Reason 是不可用的原因。
	Reason string `json:"reason,omitempty"`
	// Msg 是不可用时展示给用户的提示。
	Msg string `json:"msg,omitempty"`
	// Model 是本人使用这项能力时首先会用的模型；不可用时为空。
	Model *AIModelUsed `json:"model,omitempty"`
	// MayUsePublic 为 true 表示这项能力对本人可能使用第三方公网模型（内容脱敏后发往公网）。
	MayUsePublic bool `json:"may_use_public"`
}

// AIQuota 是本人今天的 token 额度。
type AIQuota struct {
	// DailyLimit 是每人每天的 token 上限。
	DailyLimit int64 `json:"daily_limit"`
	// Used 是今天已用的 token 数（输入加输出）。
	Used int64 `json:"used"`
	// UsedPct 是已用百分比，0 到 100。
	UsedPct int `json:"used_pct"`
	// ResetsAt 是额度恢复的时间（北京时间次日 0 点）。
	ResetsAt time.Time `json:"resets_at"`
}

// AIConvResponse 是 POST /api/v1/ai/conv 的响应。
type AIConvResponse struct {
	// ConvID 是本人的 AI 助手会话 ID（type 为 app）。
	ConvID int64 `json:"conv_id"`
	// AppID 是“AI 助手”应用 ID，即会话的 peer_app_id。
	AppID int64 `json:"app_id"`
	// Created 为 true 表示本次新建了会话。
	Created bool `json:"created"`
}

// AIClearContextRequest 是 POST /api/v1/ai/chat/clear-context 的请求：“新对话”。
// 响应是写入 AI 助手会话的那条系统消息（Message）。
type AIClearContextRequest struct {
	// MsgID 是分隔消息的 ID（UUIDv7），由客户端生成；重发同一 ID 只写一次。
	MsgID string `json:"msg_id"`
}

// AIRegenerateRequest 是 POST /api/v1/ai/chat/regenerate 的请求：对 AI 助手会话里的一个提问重新生成回答。
type AIRegenerateRequest struct {
	// MsgID 是提问消息的 ID，必须是本人在自己的 AI 助手会话里发的。
	MsgID string `json:"msg_id"`
	// Feature 是按哪种模式回答：chat（默认）或 kb。
	Feature string `json:"feature,omitempty"`
	// SpaceIDs 是知识库模式指定的空间，为空表示本人有权限的全部空间。
	SpaceIDs []int64 `json:"space_ids,omitempty"`
}

// AISummaryRequest 是 POST /api/v1/ai/summary 的请求。
type AISummaryRequest struct {
	// ConvID 是要总结的会话，本人必须是成员。
	ConvID int64 `json:"conv_id"`
	// Range 是总结范围：unread 或 today。
	Range string `json:"range"`
}

// AIWritingRequest 是 POST /api/v1/ai/writing 的请求。
type AIWritingRequest struct {
	// Scene 是场景：chat（聊天输入框）或 notice（公告编辑器）。
	Scene string `json:"scene"`
	// Action 是动作：rewrite、polish、shorten、expand、translate、reply、draft。
	Action string `json:"action"`
	// Text 是选中的文字；reply 时可填输入框里已有的草稿，draft 时不填。
	Text string `json:"text,omitempty"`
	// Instruction 是补充要求，例如“语气正式”；draft 时必填，即“告诉 AI 要写什么”。
	Instruction string `json:"instruction,omitempty"`
	// TargetLang 是翻译的目标语言：zh 或 en，只在 translate 时必填。
	TargetLang string `json:"target_lang,omitempty"`
	// ConvID 是所在会话，只在 reply 时必填。
	ConvID int64 `json:"conv_id,omitempty"`
}

// AIKBAskRequest 是 POST /api/v1/ai/kb/ask 的请求。
type AIKBAskRequest struct {
	// Question 是问题，最多 2000 字。
	Question string `json:"question"`
	// ConvID 是本人的 AI 助手会话：填了就把提问和回答写入该会话（知识库模式）；不填则结果只返回给本终端（问这个文件）。
	ConvID int64 `json:"conv_id,omitempty"`
	// MsgID 是提问消息的 ID（UUIDv7），由客户端生成；填了 conv_id 时必填，重发同一 ID 只写一次。
	MsgID string `json:"msg_id,omitempty"`
	// SpaceIDs 是指定检索的空间，必须是本人有权限的；为空表示全部有权限的空间。
	SpaceIDs []int64 `json:"space_ids,omitempty"`
	// FileID 是“问这个文件”的文件，必须是本人能打开的文件库文件。
	FileID int64 `json:"file_id,omitempty"`
}

// AIForwardRequest 是 POST /api/v1/ai/forward 的请求：转发 AI 内容，保留“由 AI 生成”标识。
// task_id 和 msg_id 二选一。
type AIForwardRequest struct {
	// TaskID 是要转发的会话总结任务，须是本人发起、已结束且仍在保留期内的。
	TaskID string `json:"task_id,omitempty"`
	// MsgID 是要转发的 AI 消息（带 ai 字段），本人须能看到它。
	MsgID string `json:"msg_id,omitempty"`
	// Targets 是转发目标，1 到 9 个会话。
	Targets []AIForwardTarget `json:"targets"`
}

// AIForwardTarget 是一个转发目标。
type AIForwardTarget struct {
	// ConvID 是目标会话，本人必须是成员。
	ConvID int64 `json:"conv_id"`
	// MsgID 是新消息的 ID（UUIDv7），由客户端生成；重发同一 ID 只写一次。
	MsgID string `json:"msg_id"`
}

// AIForwardResponse 是 POST /api/v1/ai/forward 的响应：写入各目标会话的消息，顺序同 targets。
type AIForwardResponse struct {
	// Items 是写入的消息，sender_kind 为 user，带 ai 字段（forwarded 为 true）。
	Items []Message `json:"items"`
}

// ---------------------------------------------------------------------------
// 后台接口：/api/v1/admin/ai（只有系统管理员）
// ---------------------------------------------------------------------------

// AIProvider 是一个模型提供方（ai_providers）。
type AIProvider struct {
	// ID 是提供方 ID。
	ID int64 `json:"id"`
	// Name 是名称，例如“单位大模型平台”“DeepSeek”，会显示在用户界面的模型标注里。
	Name string `json:"name"`
	// Kind 是类型：intranet 或 public。
	Kind string `json:"kind"`
	// BaseURL 是 OpenAI 兼容接口的地址，例如 https://api.deepseek.com/v1。
	BaseURL string `json:"base_url"`
	// APIKeySet 为 true 表示已填写密钥。密钥只写不读。
	APIKeySet bool `json:"api_key_set"`
	// APIKeyMasked 是脱敏后的密钥，只显示末 4 位，例如 ••••3f9a。
	APIKeyMasked string `json:"api_key_masked,omitempty"`
	// Models 是可用的模型名。
	Models []string `json:"models"`
	// MaxConcurrency 是同时进行的请求上限，超出时排队。
	MaxConcurrency int `json:"max_concurrency"`
	// TimeoutS 是等待首个输出片段的超时，秒。
	TimeoutS int `json:"timeout_s"`
	// UseProxy 为 true 表示经出网代理访问，只用于公网提供方。
	UseProxy bool `json:"use_proxy"`
	// Enabled 为 false 表示已停用。
	Enabled bool `json:"enabled"`
	// Status 是当前状态：ok、down、disabled、not_configured、public_off。
	Status string `json:"status"`
	// LastError 是最近一次失败的原因，不含密钥。
	LastError string `json:"last_error,omitempty"`
	// LastErrorAt 是最近一次失败的时间。
	LastErrorAt *time.Time `json:"last_error_at,omitempty"`
	// UpdatedAt 是最后修改时间。
	UpdatedAt time.Time `json:"updated_at"`
	// UpdatedBy 是最后修改人。
	UpdatedBy *UserRef `json:"updated_by,omitempty"`
}

// AIProviderListResponse 是 GET /api/v1/admin/ai/providers 的响应。
type AIProviderListResponse struct {
	// Items 是全部提供方，按建立时间排列。
	Items []AIProvider `json:"items"`
}

// AIProviderCreateRequest 是 POST /api/v1/admin/ai/providers 的请求。
type AIProviderCreateRequest struct {
	// Name 是名称，最多 32 字，不能重名。
	Name string `json:"name"`
	// Kind 是类型：intranet 或 public；建立后不能改。
	Kind string `json:"kind"`
	// BaseURL 是接口地址；公网提供方必须是 https。
	BaseURL string `json:"base_url"`
	// APIKey 是密钥，可空（内网平台不要求密钥时）。
	APIKey string `json:"api_key,omitempty"`
	// Models 是可用的模型名，至少 1 个。
	Models []string `json:"models"`
	// MaxConcurrency 是并发上限，1 到 256。
	MaxConcurrency int `json:"max_concurrency"`
	// TimeoutS 是首个片段的超时，秒，5 到 120；不填为 30。
	TimeoutS int `json:"timeout_s,omitempty"`
	// UseProxy 为 true 表示经出网代理访问，只能用于公网提供方。
	UseProxy bool `json:"use_proxy,omitempty"`
	// Enabled 是否启用；不填为 false。
	Enabled bool `json:"enabled,omitempty"`
}

// AIProviderUpdateRequest 是 PATCH /api/v1/admin/ai/providers/{id} 的请求，只改出现的字段；kind 不能改。
type AIProviderUpdateRequest struct {
	// Name 是新名称。
	Name *string `json:"name,omitempty"`
	// BaseURL 是新地址。
	BaseURL *string `json:"base_url,omitempty"`
	// APIKey 是新密钥；不出现表示不改，空字符串表示清除。
	APIKey *string `json:"api_key,omitempty"`
	// Models 是新的模型名列表，整体替换。
	Models []string `json:"models,omitempty"`
	// MaxConcurrency 是新的并发上限。
	MaxConcurrency *int `json:"max_concurrency,omitempty"`
	// TimeoutS 是新的超时。
	TimeoutS *int `json:"timeout_s,omitempty"`
	// UseProxy 是否经出网代理。
	UseProxy *bool `json:"use_proxy,omitempty"`
	// Enabled 是否启用。
	Enabled *bool `json:"enabled,omitempty"`
}

// AIProviderTestResponse 是 POST /api/v1/admin/ai/providers/{id}/test 的响应。
type AIProviderTestResponse struct {
	// OK 为 true 表示调用成功。
	OK bool `json:"ok"`
	// Model 是测试用的模型（可用模型里的第一个）。
	Model string `json:"model"`
	// LatencyMS 是收到首个片段的耗时，毫秒。
	LatencyMS int `json:"latency_ms"`
	// Err 是失败原因，只在 ok 为 false 时出现。
	Err *Error `json:"err,omitempty"`
}

// AIModelRef 是能力路由里引用的一个模型。
type AIModelRef struct {
	// ProviderID 是提供方 ID。
	ProviderID int64 `json:"provider_id"`
	// Model 是模型名，必须在该提供方的 models 里。
	Model string `json:"model"`
	// ProviderName 是提供方名称，响应里由服务端补全，请求里不用填。
	ProviderName string `json:"provider_name,omitempty"`
	// ProviderKind 是提供方类型，响应里由服务端补全，请求里不用填。
	ProviderKind string `json:"provider_kind,omitempty"`
}

// AIRoute 是一项能力的路由（ai_routes）。
type AIRoute struct {
	// Feature 是能力：chat、summary、writing、kb。
	Feature string `json:"feature"`
	// Primary 是首选模型，未配置为 null。
	Primary *AIModelRef `json:"primary"`
	// Fallback 是备选模型，未配置为 null。
	Fallback *AIModelRef `json:"fallback"`
	// AllowPublic 为 true 表示这项能力允许使用公网模型（还要公网总开关开启、本人在开放范围内）。
	AllowPublic bool `json:"allow_public"`
	// PublicScope 是公网开放范围：all 或 depts。
	PublicScope string `json:"public_scope"`
	// PublicDepts 是开放公网的部门，只在 depts 时有意义。
	PublicDepts []DeptRef `json:"public_depts"`
	// UpdatedAt 是最后修改时间，从未修改为 null。
	UpdatedAt *time.Time `json:"updated_at"`
	// UpdatedBy 是最后修改人。
	UpdatedBy *UserRef `json:"updated_by"`
}

// AIRouteListResponse 是 GET /api/v1/admin/ai/routes 的响应，固定 4 项。
type AIRouteListResponse struct {
	// Items 是四项能力的路由，按 chat、summary、writing、kb 的顺序。
	Items []AIRoute `json:"items"`
}

// AIRouteUpdateRequest 是 PUT /api/v1/admin/ai/routes/{feature} 的请求，整体替换。
type AIRouteUpdateRequest struct {
	// Primary 是首选模型。
	Primary AIModelRef `json:"primary"`
	// Fallback 是备选模型，可为 null。
	Fallback *AIModelRef `json:"fallback"`
	// AllowPublic 是否允许公网模型。
	AllowPublic bool `json:"allow_public"`
	// PublicScope 是公网开放范围：all 或 depts；不填为 depts。
	PublicScope string `json:"public_scope,omitempty"`
	// PublicDeptIDs 是开放公网的部门 ID。
	PublicDeptIDs []int64 `json:"public_dept_ids,omitempty"`
	// ConfirmPublic 是二次确认：本次修改新开放了公网（打开 allow_public、扩大范围或增加部门）时必须为 true。
	ConfirmPublic bool `json:"confirm_public,omitempty"`
}

// AISettings 是 GET /api/v1/admin/ai/settings 的响应：额度、排队、上下文、出网代理和公网总开关。
type AISettings struct {
	// DailyTokenLimit 是每人每天的 token 上限。
	DailyTokenLimit int64 `json:"daily_token_limit"`
	// OnOverload 是超出并发时的处理：queue 或 fallback。
	OnOverload string `json:"on_overload"`
	// ContextRounds 是 AI 助手会话带入的上下文轮数：10 或 20。
	ContextRounds int `json:"context_rounds"`
	// ProxyURL 是出网代理地址，例如 http://proxy.example.local:3128；空表示不用。
	ProxyURL string `json:"proxy_url"`
	// Public 是公网总开关，只读，改用 /public/enable、/public/disable。
	Public AIPublicSwitch `json:"public"`
	// RedactionRules 是发往公网前的脱敏规则，只读，V1 全部固定开启。
	RedactionRules []AIRedactionRule `json:"redaction_rules"`
	// UpdatedAt 是最后修改时间，从未修改为 null。
	UpdatedAt *time.Time `json:"updated_at"`
	// UpdatedBy 是最后修改人。
	UpdatedBy *UserRef `json:"updated_by"`
}

// AISettingsUpdateRequest 是 PUT /api/v1/admin/ai/settings 的请求，整体替换。
type AISettingsUpdateRequest struct {
	// DailyTokenLimit 是每人每天的 token 上限，大于 0。
	DailyTokenLimit int64 `json:"daily_token_limit"`
	// OnOverload 是 queue 或 fallback。
	OnOverload string `json:"on_overload"`
	// ContextRounds 是 10 或 20。
	ContextRounds int `json:"context_rounds"`
	// ProxyURL 是出网代理地址，http 或 https；空表示不用。
	ProxyURL string `json:"proxy_url"`
}

// AIPublicSwitch 是公网大模型的总开关。
type AIPublicSwitch struct {
	// Enabled 为 true 表示已开启。
	Enabled bool `json:"enabled"`
	// ApprovalNo 是保密部门的批准文号，开启时填写。
	ApprovalNo string `json:"approval_no,omitempty"`
	// ChangedBy 是最近一次开启或关闭的操作人。
	ChangedBy *UserRef `json:"changed_by,omitempty"`
	// ChangedAt 是最近一次开启或关闭的时间。
	ChangedAt *time.Time `json:"changed_at,omitempty"`
}

// AIPublicEnableRequest 是 POST /api/v1/admin/ai/public/enable 的请求。
type AIPublicEnableRequest struct {
	// ApprovalNo 是保密部门的批准文号，必填，最多 64 字。
	ApprovalNo string `json:"approval_no"`
	// Acknowledged 是二次确认，必须为 true，对应确认框里“我已知晓……”。
	Acknowledged bool `json:"acknowledged"`
}

// AIRedactionRule 是一条脱敏规则。
type AIRedactionRule struct {
	// Kind 是规则：phone、id_card、bank_card、email、intranet_ip。
	Kind string `json:"kind"`
	// Name 是中文名，例如“手机号”。
	Name string `json:"name"`
	// Placeholder 是替换后的占位符示例，例如“[手机号1]”。
	Placeholder string `json:"placeholder"`
}

// AISensitiveWords 是 GET /api/v1/admin/ai/sensitive-words 的响应：命中即不发往公网的词。
type AISensitiveWords struct {
	// Builtin 是随系统发布的最小敏感词表，后台不能改。
	Builtin []string `json:"builtin"`
	// Custom 是管理员补充的词。
	Custom []string `json:"custom"`
	// UpdatedAt 是补充词的最后修改时间，从未修改为 null。
	UpdatedAt *time.Time `json:"updated_at"`
	// UpdatedBy 是最后修改人。
	UpdatedBy *UserRef `json:"updated_by"`
}

// AISensitiveWordsUpdateRequest 是 PUT /api/v1/admin/ai/sensitive-words 的请求，整体替换补充词。
type AISensitiveWordsUpdateRequest struct {
	// Custom 是补充词，最多 1000 个，每个 1 到 32 字。
	Custom []string `json:"custom"`
}

// AIUsageQuery 是用量统计接口的查询参数。
type AIUsageQuery struct {
	// From 是起始日期（含），北京时间，格式 2027-01-01。
	From string `json:"from" form:"from"`
	// To 是截止日期（含），格式同上，与 from 相隔不超过 366 天。
	To string `json:"to" form:"to"`
	// GroupBy 是分组：user、dept、feature、model，只用于 /usage 和 /usage/export。
	GroupBy string `json:"group_by,omitempty" form:"group_by"`
	// Cursor 是分页游标。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
	// Limit 是每页条数，默认 50，最大 200。
	Limit int `json:"limit,omitempty" form:"limit"`
}

// AIUsageOverview 是 GET /api/v1/admin/ai/usage/overview 的响应。
type AIUsageOverview struct {
	// From、To 是统计的日期范围。
	From string `json:"from"`
	To   string `json:"to"`
	// Tokens 是范围内的 token 总数（输入加输出）。
	Tokens int64 `json:"tokens"`
	// Requests 是范围内的请求次数。
	Requests int64 `json:"requests"`
	// UsersUsed 是范围内用过 AI 的人数。
	UsersUsed int `json:"users_used"`
	// UsersTotal 是当前启用的账号总数。
	UsersTotal int `json:"users_total"`
	// PublicEnabled 是公网总开关当前是否开启。
	PublicEnabled bool `json:"public_enabled"`
	// PublicRequests 是范围内发往公网的请求次数。
	PublicRequests int64 `json:"public_requests"`
	// QuotaHits 是范围内触达每日上限的人次。
	QuotaHits int `json:"quota_hits"`
	// DailyTokenLimit 是当前的每人每天上限。
	DailyTokenLimit int64 `json:"daily_token_limit"`
	// TodayRequests 是今天截至 as_of 的请求次数。
	TodayRequests int64 `json:"today_requests"`
	// AsOf 是统计截至的时间。
	AsOf time.Time `json:"as_of"`
}

// AIUsageRow 是用量统计的一行；按 group_by 只填 user、dept、feature、model 中对应的一个（按人时同时给出部门）。
type AIUsageRow struct {
	// User 是人员，group_by 为 user 时出现。
	User *UserRef `json:"user,omitempty"`
	// Dept 是部门：group_by 为 dept 时出现；为 user 时是此人的主部门。
	Dept *DeptRef `json:"dept,omitempty"`
	// Feature 是能力，group_by 为 feature 时出现。
	Feature string `json:"feature,omitempty"`
	// Model 是模型，group_by 为 model 时出现。
	Model *AIModelRef `json:"model,omitempty"`
	// Requests 是请求次数。
	Requests int64 `json:"requests"`
	// TokensIn、TokensOut 是输入、输出 token 数；Tokens 是两者之和。
	TokensIn  int64 `json:"tokens_in"`
	TokensOut int64 `json:"tokens_out"`
	Tokens    int64 `json:"tokens"`
	// Users 是用过的人数；按人统计时不出现。
	Users int `json:"users,omitempty"`
	// PublicRequests 是其中发往公网的请求次数。
	PublicRequests int64 `json:"public_requests"`
	// QuotaHits 是触达每日上限的人次。
	QuotaHits int `json:"quota_hits"`
}

// AIUsageListResponse 是 GET /api/v1/admin/ai/usage 的响应，按 tokens 从多到少排列。
type AIUsageListResponse struct {
	// Items 是本页的统计行。
	Items []AIUsageRow `json:"items"`
	// NextCursor 是下一页的游标，为空表示没有更多。
	NextCursor string `json:"next_cursor,omitempty"`
}

// AIUsageDay 是一天的用量。
type AIUsageDay struct {
	// Date 是日期，北京时间，格式 2027-01-11。
	Date string `json:"date"`
	// Requests 是请求次数。
	Requests int64 `json:"requests"`
	// Tokens 是 token 数。
	Tokens int64 `json:"tokens"`
}

// AIUsageDailyResponse 是 GET /api/v1/admin/ai/usage/daily 的响应，按日期从早到晚、每天一项（没有请求的天也列出）。
type AIUsageDailyResponse struct {
	// Items 是每天的用量。
	Items []AIUsageDay `json:"items"`
}

// AISpaceRef 是引用一个文件库空间时的最小信息。
type AISpaceRef struct {
	// ID 是空间 ID，见 docs/api/http/spaces.md。
	ID int64 `json:"id"`
	// Name 是空间名称。
	Name string `json:"name"`
}

// AIKBStats 是 GET /api/v1/admin/ai/kb/stats 的响应：知识库索引的整体状态。
type AIKBStats struct {
	// Done 是已入库的文件数。
	Done int64 `json:"done"`
	// Pending 是排队和解析中的文件数（积压）。
	Pending int64 `json:"pending"`
	// Failed 是失败的文件数。
	Failed int64 `json:"failed"`
	// Skipped 是不入库的文件数。
	Skipped int64 `json:"skipped"`
	// Chunks 是知识库索引里的片段总数。
	Chunks int64 `json:"chunks"`
	// OldestPendingAt 是积压里最早一个文件的入队时间，没有积压为 null。
	OldestPendingAt *time.Time `json:"oldest_pending_at"`
	// Rebuilding 为 true 表示正在全量重建。
	Rebuilding bool `json:"rebuilding"`
	// RebuildStartedAt 是正在进行或最近一次全量重建的开始时间。
	RebuildStartedAt *time.Time `json:"rebuild_started_at,omitempty"`
}

// AIKBJobQuery 是 GET /api/v1/admin/ai/kb/jobs 的查询参数。
type AIKBJobQuery struct {
	// Status 是按状态筛选：pending、done、failed、skipped；不填为全部。
	Status string `json:"status,omitempty" form:"status"`
	// SpaceID 是按空间筛选。
	SpaceID int64 `json:"space_id,omitempty" form:"space_id"`
	// Cursor 是分页游标。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
	// Limit 是每页条数，默认 50，最大 200。
	Limit int `json:"limit,omitempty" form:"limit"`
}

// AIKBJob 是一个文件的知识库索引状态（ai_index_jobs）。
type AIKBJob struct {
	// FileID 是文件 ID。
	FileID int64 `json:"file_id"`
	// FileName 是文件名。
	FileName string `json:"file_name"`
	// Space 是所在空间。
	Space AISpaceRef `json:"space"`
	// Status 是状态：pending、done、failed、skipped。
	Status string `json:"status"`
	// SkipReason 是不入库的原因，只在 skipped 时出现。
	SkipReason string `json:"skip_reason,omitempty"`
	// Chunks 是切出的片段数。
	Chunks int `json:"chunks"`
	// Error 是失败原因，只在 failed 时出现。
	Error string `json:"error,omitempty"`
	// UpdatedAt 是状态最后变化的时间。
	UpdatedAt time.Time `json:"updated_at"`
}

// AIKBJobListResponse 是 GET /api/v1/admin/ai/kb/jobs 的响应，按 updated_at 从新到旧。
type AIKBJobListResponse struct {
	// Items 是本页的文件。
	Items []AIKBJob `json:"items"`
	// NextCursor 是下一页的游标，为空表示没有更多。
	NextCursor string `json:"next_cursor,omitempty"`
}

// AIKBRetryRequest 是 POST /api/v1/admin/ai/kb/jobs/retry 的请求。
type AIKBRetryRequest struct {
	// FileIDs 是要重试的文件；不填表示全部失败的文件。
	FileIDs []int64 `json:"file_ids,omitempty"`
}

// AIKBQueuedResponse 是重试和全量重建的响应。
type AIKBQueuedResponse struct {
	// Queued 是重新加入索引队列的文件数。
	Queued int64 `json:"queued"`
}

// AIMetrics 是 GET /api/v1/admin/ai/metrics 的响应：模型服务指标，AI 用量页和后台概览页共用。
type AIMetrics struct {
	// At 是采集时间。
	At time.Time `json:"at"`
	// WindowS 是首字延迟、失败率的统计窗口，秒。
	WindowS int `json:"window_s"`
	// QueueLen 是当前排队的请求数（全部提供方之和）。
	QueueLen int `json:"queue_len"`
	// InFlight 是当前进行中的请求数。
	InFlight int `json:"in_flight"`
	// TTFTP95MS 是窗口内首字延迟的 P95，毫秒；窗口内没有请求为 0。
	TTFTP95MS int `json:"ttft_p95_ms"`
	// FailRate 是窗口内的失败率，0 到 1。
	FailRate float64 `json:"fail_rate"`
	// KBBacklog 是知识库索引积压的文件数。
	KBBacklog int64 `json:"kb_backlog"`
	// PublicEnabled 是公网总开关是否开启。
	PublicEnabled bool `json:"public_enabled"`
	// PublicRequestsToday 是今天发往公网的请求次数。
	PublicRequestsToday int64 `json:"public_requests_today"`
	// Providers 是各提供方的指标。
	Providers []AIProviderMetrics `json:"providers"`
}

// AIProviderMetrics 是一个提供方的指标。
type AIProviderMetrics struct {
	// ID 是提供方 ID。
	ID int64 `json:"id"`
	// Name 是名称。
	Name string `json:"name"`
	// Kind 是类型：intranet 或 public。
	Kind string `json:"kind"`
	// Status 是状态：ok、down、disabled、not_configured、public_off。
	Status string `json:"status"`
	// InFlight 是进行中的请求数。
	InFlight int `json:"in_flight"`
	// MaxConcurrency 是并发上限。
	MaxConcurrency int `json:"max_concurrency"`
	// QueueLen 是排队数。
	QueueLen int `json:"queue_len"`
	// TTFTP95MS 是窗口内首字延迟的 P95，毫秒。
	TTFTP95MS int `json:"ttft_p95_ms"`
	// FailRate 是窗口内的失败率，0 到 1。
	FailRate float64 `json:"fail_rate"`
	// Requests 是窗口内的请求次数。
	Requests int64 `json:"requests"`
}

// ---------------------------------------------------------------------------
// 审计接口：/api/v1/audit/ai-*（只有审计员）
// ---------------------------------------------------------------------------

// AIPublicLogQuery 是公网留存查询和导出的参数。
type AIPublicLogQuery struct {
	// UserID 是按人员筛选。
	UserID int64 `json:"user_id,omitempty" form:"user_id"`
	// DeptID 是按部门筛选（含下级部门，按提问人当前所属部门）。
	DeptID int64 `json:"dept_id,omitempty" form:"dept_id"`
	// Feature 是按能力筛选。
	Feature string `json:"feature,omitempty" form:"feature"`
	// ProviderID 是按提供方筛选。
	ProviderID int64 `json:"provider_id,omitempty" form:"provider_id"`
	// From、To 是时间范围（RFC 3339），含起点不含终点。
	From *time.Time `json:"from,omitempty" form:"from"`
	To   *time.Time `json:"to,omitempty" form:"to"`
	// Cursor 是分页游标，导出时不用。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
	// Limit 是每页条数，默认 50，最大 200，导出时不用。
	Limit int `json:"limit,omitempty" form:"limit"`
}

// AIPublicLog 是一条发往公网的请求和回答（ai_public_logs，脱敏后的版本）。
// 列表里只给 question_preview、response_preview；详情里给 request、response 全文。
type AIPublicLog struct {
	// UsageID 是调用记录 ID。
	UsageID int64 `json:"usage_id"`
	// At 是调用时间。
	At time.Time `json:"at"`
	// User 是提问人。
	User UserRef `json:"user"`
	// Dept 是提问人的主部门。
	Dept *DeptRef `json:"dept"`
	// Feature 是能力。
	Feature string `json:"feature"`
	// ProviderName 是提供方名称。
	ProviderName string `json:"provider_name"`
	// Model 是模型名。
	Model string `json:"model"`
	// Status 是调用结果：ok、error、stopped。
	Status string `json:"status"`
	// TokensIn、TokensOut 是输入、输出 token 数。
	TokensIn  int64 `json:"tokens_in"`
	TokensOut int64 `json:"tokens_out"`
	// QuestionPreview 是最后一条用户提问的前 100 字，只在列表里出现。
	QuestionPreview string `json:"question_preview,omitempty"`
	// ResponsePreview 是回答的前 100 字，只在列表里出现。
	ResponsePreview string `json:"response_preview,omitempty"`
	// Request 是发往公网的全部提示词（脱敏后），只在详情里出现。
	Request []AIChatTurn `json:"request,omitempty"`
	// Response 是公网返回的回答（脱敏后、还原占位符之前），只在详情里出现。
	Response string `json:"response,omitempty"`
}

// AIChatTurn 是发往模型的一条提示词。
type AIChatTurn struct {
	// Role 是角色：system、user、assistant。
	Role string `json:"role"`
	// Content 是内容。
	Content string `json:"content"`
}

// AIPublicLogListResponse 是 GET /api/v1/audit/ai-logs 的响应，按时间从新到旧。
type AIPublicLogListResponse struct {
	// Items 是本页的留存记录（只含预览，不含全文）。
	Items []AIPublicLog `json:"items"`
	// NextCursor 是下一页的游标，为空表示没有更多。
	NextCursor string `json:"next_cursor,omitempty"`
}

// AICallQuery 是 GET /api/v1/audit/ai-calls 的查询参数。
type AICallQuery struct {
	// UserID 是按人员筛选。
	UserID int64 `json:"user_id,omitempty" form:"user_id"`
	// DeptID 是按部门筛选（含下级部门）。
	DeptID int64 `json:"dept_id,omitempty" form:"dept_id"`
	// Feature 是按能力筛选。
	Feature string `json:"feature,omitempty" form:"feature"`
	// ProviderID 是按提供方筛选。
	ProviderID int64 `json:"provider_id,omitempty" form:"provider_id"`
	// IsPublic 是只看公网或只看内网；不填为全部。
	IsPublic *bool `json:"is_public,omitempty" form:"is_public"`
	// Status 是按结果筛选：ok、error、stopped、blocked。
	Status string `json:"status,omitempty" form:"status"`
	// From、To 是时间范围（RFC 3339），含起点不含终点。
	From *time.Time `json:"from,omitempty" form:"from"`
	To   *time.Time `json:"to,omitempty" form:"to"`
	// Cursor 是分页游标。
	Cursor string `json:"cursor,omitempty" form:"cursor"`
	// Limit 是每页条数，默认 50，最大 200。
	Limit int `json:"limit,omitempty" form:"limit"`
}

// AICall 是一次模型调用的记录（ai_usage），只有元数据，不含提问和回答。
type AICall struct {
	// ID 是调用记录 ID；公网调用可用它查 /api/v1/audit/ai-logs/{usage_id}。
	ID int64 `json:"id"`
	// At 是调用时间。
	At time.Time `json:"at"`
	// User 是使用人。
	User UserRef `json:"user"`
	// Dept 是使用人的主部门。
	Dept *DeptRef `json:"dept"`
	// Feature 是能力。
	Feature string `json:"feature"`
	// ProviderID、ProviderName 是提供方；命中敏感词没有发出时为 0 和空。
	ProviderID   int64  `json:"provider_id"`
	ProviderName string `json:"provider_name"`
	// Model 是模型名。
	Model string `json:"model"`
	// IsPublic 为 true 表示发往了公网。
	IsPublic bool `json:"is_public"`
	// TokensIn、TokensOut 是输入、输出 token 数。
	TokensIn  int64 `json:"tokens_in"`
	TokensOut int64 `json:"tokens_out"`
	// LatencyMS 是总耗时，毫秒。
	LatencyMS int `json:"latency_ms"`
	// Status 是结果：ok、error、stopped、blocked。
	Status string `json:"status"`
}

// AICallListResponse 是 GET /api/v1/audit/ai-calls 的响应，按时间从新到旧。
type AICallListResponse struct {
	// Items 是本页的调用记录。
	Items []AICall `json:"items"`
	// NextCursor 是下一页的游标，为空表示没有更多。
	NextCursor string `json:"next_cursor,omitempty"`
}
