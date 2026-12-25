package stub

// AI 助手：docs/api/http/ai.md 的接口桩。本文件是模块状态、示例数据、模型路由、额度、可用状态和 AI 对话；
// 任务与 ai.delta 见 ai_task.go，总结、写作和知识库见 ai_gen.go，后台见 ai_admin.go。
// 不调用任何模型：回答由模板生成，按 aiState.interval 分段经 ai.delta 推送。

import (
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

const aiModule = "ai"

// aiAppID 是本系统自带应用“AI 助手”的应用 ID。
const aiAppID = protocol.AppIDAIAssistant

// 长度、频率和保留时间，见 docs/api/http/ai.md「频率限制与长度」「可调的默认值」。
const (
	aiTitleMax        = 30   // AI 对话标题最多 30 字
	aiAutoTitleLen    = 20   // 自动取标题时取提问的前 20 个字
	aiQuestionMax     = 2000 // 知识库问题最多 2000 字
	aiWritingMax      = 5000 // 写作文本最多 5000 字
	aiInstructionMax  = 500  // 补充要求最多 500 字
	aiApprovalMax     = 64   // 批准文号最多 64 字
	aiProviderNameMax = 32   // 提供方名称最多 32 字
	aiMaxUnfinished   = 3    // 每人同时未结束的任务
	aiPerMinute       = 20   // 每人每分钟发起的任务、转发、新建对话
	aiTaskKeep        = time.Hour
	aiQueueMax        = 100 // 每个提供方最多排队的请求
	aiForwardMax      = 9
	aiSummaryMax      = 2000 // 一次最多总结最近 2000 条
	aiGroupContext    = 20   // 群里 @AI 助手 带入的消息条数
	aiReplyContext    = 10   // 回复建议带入的消息条数
	aiKBTopK          = 8    // 知识库取最相关的 8 段
	aiKBCite          = 3    // 接口桩的回答引用前 3 段
	aiSnippetMax      = 120
	aiSelectableMax   = 10
	aiWordsMax        = 1000
	aiWordMax         = 32
	aiUsageMaxDays    = 366
	aiMetricsWindow   = 900
	aiPieceLen        = 30 // 每个 ai.delta 片段的字数
)

// aiFeatures 是四项能力，接口里固定按这个顺序。
var aiFeatures = []string{protocol.AIFeatureChat, protocol.AIFeatureSummary, protocol.AIFeatureWriting, protocol.AIFeatureKB}

// aiCST 是北京时间：额度清零、“总结今天”、用量日期都按它算。
var aiCST = time.FixedZone("CST", 8*3600)

func init() {
	registerModule(module{name: aiModule, seed: aiSeed, routes: aiRoutes})
}

func aiRoutes(s *Server, _, authed *gin.RouterGroup) {
	authed.GET("/api/v1/ai/status", s.aiHandleStatus)
	authed.GET("/api/v1/ai/models", s.aiHandleModels)
	authed.GET("/api/v1/ai/chats", s.aiHandleChatList)
	authed.POST("/api/v1/ai/chats", s.aiHandleChatCreate)
	authed.PATCH("/api/v1/ai/chats/:conv_id", s.aiHandleChatRename)
	authed.DELETE("/api/v1/ai/chats/:conv_id", s.aiHandleChatDelete)
	authed.POST("/api/v1/ai/chat/regenerate", s.aiHandleRegenerate)
	authed.POST("/api/v1/ai/summary", s.aiHandleSummary)
	authed.POST("/api/v1/ai/writing", s.aiHandleWriting)
	authed.POST("/api/v1/ai/kb/ask", s.aiHandleKBAsk)
	authed.GET("/api/v1/ai/tasks/:task_id", s.aiHandleTaskGet)
	authed.POST("/api/v1/ai/tasks/:task_id/stop", s.aiHandleTaskStop)
	authed.POST("/api/v1/ai/forward", s.aiHandleForward)

	admin := authed.Group("", s.aiAdminOnly)
	admin.GET("/api/v1/admin/ai/providers", s.aiHandleProviderList)
	admin.POST("/api/v1/admin/ai/providers", s.aiHandleProviderCreate)
	admin.PATCH("/api/v1/admin/ai/providers/:id", s.aiHandleProviderUpdate)
	admin.DELETE("/api/v1/admin/ai/providers/:id", s.aiHandleProviderDelete)
	admin.POST("/api/v1/admin/ai/providers/:id/test", s.aiHandleProviderTest)
	admin.GET("/api/v1/admin/ai/routes", s.aiHandleRouteList)
	admin.PUT("/api/v1/admin/ai/routes/:feature", s.aiHandleRouteUpdate)
	admin.GET("/api/v1/admin/ai/settings", s.aiHandleSettingsGet)
	admin.PUT("/api/v1/admin/ai/settings", s.aiHandleSettingsUpdate)
	admin.POST("/api/v1/admin/ai/public/enable", s.aiHandlePublicEnable)
	admin.POST("/api/v1/admin/ai/public/disable", s.aiHandlePublicDisable)
	admin.GET("/api/v1/admin/ai/sensitive-words", s.aiHandleWordsGet)
	admin.PUT("/api/v1/admin/ai/sensitive-words", s.aiHandleWordsUpdate)
	admin.GET("/api/v1/admin/ai/usage/overview", s.aiHandleUsageOverview)
	admin.GET("/api/v1/admin/ai/usage", s.aiHandleUsage)
	admin.GET("/api/v1/admin/ai/usage/daily", s.aiHandleUsageDaily)
	admin.GET("/api/v1/admin/ai/usage/export", s.aiHandleUsageExport)
	admin.GET("/api/v1/admin/ai/kb/stats", s.aiHandleKBStats)
	admin.GET("/api/v1/admin/ai/kb/jobs", s.aiHandleKBJobs)
	admin.POST("/api/v1/admin/ai/kb/jobs/retry", s.aiHandleKBRetry)
	admin.POST("/api/v1/admin/ai/kb/rebuild", s.aiHandleKBRebuild)
	admin.GET("/api/v1/admin/ai/metrics", s.aiHandleMetrics)
}

// ---- 模块状态 ----

// aiState 是 AI 模块的全部状态，由 Server.mu 保护。
type aiState struct {
	interval time.Duration // ai.delta 两个片段之间的间隔；测试里设为 0
	kbDelay  time.Duration // 知识库重试、全量重建多久后完成

	chats      map[int64]*aiChat  // 会话 ID → AI 对话
	tasks      map[string]*aiTask // 任务 ID → 任务
	byQuestion map[string]string  // 知识库提问的消息 ID → 任务 ID：重发同一 ID 只建一个任务
	triggered  map[string]bool    // 已经触发过 @AI 助手 的群消息 ID

	providers []*aiProvider // 按建立时间
	routes    map[string]*aiRoute
	settings  aiSettings
	public    protocol.AIPublicSwitch
	builtin   []string // 内置敏感词
	custom    []string // 管理员补充的敏感词
	wordsAt   *time.Time
	wordsBy   *protocol.UserRef

	running map[int64]int       // 提供方 ID → 进行中的任务数
	queues  map[int64][]*aiTask // 提供方 ID → 排队的任务

	usage []aiUsage
	hits  map[aiHitKey]bool // 当天触达过额度上限的人

	taskStarts  map[int64][]time.Time // 频率限制：发起任务、新建对话、转发的时间
	chatCreates map[int64][]time.Time
	forwards    map[int64][]time.Time

	spaces     []aiSpace
	docs       []*aiDoc
	rebuilding bool
	rebuildAt  *time.Time
}

func aiSt(s *Server) *aiState { return modState[aiState](s, aiModule) }

// aiChat 是一个 AI 对话（会话本身在 s.convs，type 为 app）。
type aiChat struct {
	owner     int64
	title     string
	renamed   bool  // 重命名过的不再自动取标题
	deleted   bool  // 从本人的 AI 对话列表删除过
	hiddenSeq int64 // 删除时的最大序号；之后又有新消息时重新出现
}

type aiProvider struct {
	id          int64
	name        string
	kind        string
	baseURL     string
	apiKey      string
	models      []string
	maxConc     int
	timeoutS    int
	useProxy    bool
	enabled     bool
	down        bool // 示例数据：最近连续失败
	lastError   string
	lastErrorAt *time.Time
	updatedAt   time.Time
	updatedBy   *protocol.UserRef
}

// aiRef 是一个模型：提供方 ID 和模型名。
type aiRef struct {
	pid   int64
	model string
}

func (r aiRef) id() string { return strconv.FormatInt(r.pid, 10) + ":" + r.model }

type aiRoute struct {
	feature     string
	primary     *aiRef
	fallback    *aiRef
	selectable  []aiRef
	allowPublic bool
	scope       string
	depts       []int64
	updatedAt   *time.Time
	updatedBy   *protocol.UserRef
}

type aiSettings struct {
	dailyLimit    int64
	onOverload    string
	contextRounds int
	proxyURL      string
	updatedAt     *time.Time
	updatedBy     *protocol.UserRef
}

// aiUsage 是一条调用记录（ai_usage）。
type aiUsage struct {
	date    string // 北京时间的日期，2006-01-02
	userID  int64
	feature string
	ref     aiRef
	pname   string
	pkind   string
	in, out int64
}

type aiHitKey struct {
	date   string
	userID int64
}

// ---- 示例数据 ----

func aiSeed(s *Server) {
	st := aiSt(s)
	now := s.aiNow()
	st.interval = 100 * time.Millisecond
	st.kbDelay = 5 * time.Second
	st.chats = map[int64]*aiChat{}
	st.tasks = map[string]*aiTask{}
	st.byQuestion = map[string]string{}
	st.triggered = map[string]bool{}
	st.running = map[int64]int{}
	st.queues = map[int64][]*aiTask{}
	st.hits = map[aiHitKey]bool{}
	st.taskStarts = map[int64][]time.Time{}
	st.chatCreates = map[int64][]time.Time{}
	st.forwards = map[int64][]time.Time{}

	admin := s.userRef(9)
	set := now.Add(-30 * 24 * time.Hour).Truncate(time.Minute)
	downAt := now.Add(-2 * time.Minute)
	st.providers = []*aiProvider{
		{id: 1, name: "单位大模型平台", kind: protocol.AIProviderIntranet, baseURL: "http://llm.intranet.local/v1", //nolint:gosec // 示例密钥，不是真实凭据
			apiKey: "sk-intranet-7c1e", models: []string{"qwen2.5-72b-instruct", "qwen2.5-7b-instruct"},
			maxConc: 16, timeoutS: 30, enabled: true, updatedAt: set, updatedBy: &admin},
		{id: 2, name: "单位大模型平台（备用）", kind: protocol.AIProviderIntranet, baseURL: "http://llm-b.intranet.local/v1",
			models: []string{"qwen2.5-14b-instruct"}, maxConc: 8, timeoutS: 30, enabled: true,
			down: true, lastError: "连接超时：30 秒内没有收到首个片段", lastErrorAt: &downAt, updatedAt: set, updatedBy: &admin},
		{id: 3, name: "DeepSeek", kind: protocol.AIProviderPublic, baseURL: "https://api.deepseek.com/v1", //nolint:gosec // 示例密钥，不是真实凭据
			apiKey: "sk-public-3f9a", models: []string{"deepseek-chat"}, maxConc: 8, timeoutS: 30, enabled: true,
			updatedAt: set, updatedBy: &admin},
	}
	q72 := aiRef{1, "qwen2.5-72b-instruct"}
	q7 := aiRef{1, "qwen2.5-7b-instruct"}
	route := func(f string, fb *aiRef, sel []aiRef, allow bool, depts []int64) *aiRoute {
		p := q72
		return &aiRoute{feature: f, primary: &p, fallback: fb, selectable: sel, allowPublic: allow,
			scope: protocol.AIPublicScopeDepts, depts: depts, updatedAt: &set, updatedBy: &admin}
	}
	st.routes = map[string]*aiRoute{
		protocol.AIFeatureChat:    route(protocol.AIFeatureChat, &q7, []aiRef{q7, {3, "deepseek-chat"}}, true, []int64{3}),
		protocol.AIFeatureSummary: route(protocol.AIFeatureSummary, &q7, nil, false, nil),
		protocol.AIFeatureWriting: route(protocol.AIFeatureWriting, &q7, []aiRef{{2, "qwen2.5-14b-instruct"}}, false, nil),
		protocol.AIFeatureKB:      route(protocol.AIFeatureKB, &q7, nil, false, nil),
	}
	st.settings = aiSettings{dailyLimit: 200000, onOverload: protocol.AIOverloadQueue, contextRounds: 20}
	st.builtin = []string{"绝密", "机密", "涉密"}
	st.custom = []string{}
	st.seedUsage(now)
	s.aiSeedKB(now)
}

// seedUsage 生成最近 30 天的调用记录：王强今天已用 24000（12%），吴昊今天已用完额度。
func (st *aiState) seedUsage(now time.Time) {
	today := aiDay(now)
	add := func(date string, uid int64, feature string, model string, in, out int64) {
		p := st.provider(1)
		st.usage = append(st.usage, aiUsage{date: date, userID: uid, feature: feature, ref: aiRef{1, model},
			pname: p.name, pkind: p.kind, in: in, out: out})
	}
	users := []int64{9, 21, 12, 17, 19, 41, 51}
	for k := 29; k >= 1; k-- {
		date := aiDay(now.Add(-time.Duration(k) * 24 * time.Hour))
		for i, uid := range users {
			n := (k+i)%3 + 1
			for j := 0; j < n; j++ {
				f := aiFeatures[(k+i+j)%len(aiFeatures)]
				model := "qwen2.5-72b-instruct"
				if (k+j)%5 == 0 {
					model = "qwen2.5-7b-instruct"
				}
				in := int64(1000 * ((k*7+i*3+j)%9 + 2))
				add(date, uid, f, model, in, in/4)
			}
		}
	}
	for i := 0; i < 3; i++ {
		add(today, 9, aiFeatures[i], "qwen2.5-72b-instruct", 6000, 2000)
	}
	for i := 0; i < 4; i++ {
		add(today, 19, protocol.AIFeatureChat, "qwen2.5-72b-instruct", 40000, 10000)
	}
	add(today, 17, protocol.AIFeatureSummary, "qwen2.5-7b-instruct", 2400, 600)
	st.hits[aiHitKey{today, 19}] = true
}

// ---- 时间与小工具 ----

func (s *Server) aiNow() time.Time { return s.now().UTC().Truncate(time.Millisecond) }

// aiDay 是 t 在北京时间的日期。
func aiDay(t time.Time) string { return t.In(aiCST).Format(time.DateOnly) }

// aiDayStart 是 t 所在的北京时间当天 0 点。
func aiDayStart(t time.Time) time.Time {
	l := t.In(aiCST)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, aiCST)
}

func aiRunes(s string) int { return utf8.RuneCountInString(s) }

func (st *aiState) provider(id int64) *aiProvider {
	for _, p := range st.providers {
		if p.id == id {
			return p
		}
	}
	return nil
}

// status 是提供方当前的状态。
func (st *aiState) status(p *aiProvider) string {
	switch {
	case !p.enabled:
		return protocol.AIProviderStatusDisabled
	case p.baseURL == "" || len(p.models) == 0:
		return protocol.AIProviderStatusNotConfigured
	case p.kind == protocol.AIProviderPublic && !st.public.Enabled:
		return protocol.AIProviderStatusPublicOff
	case p.down:
		return protocol.AIProviderStatusDown
	}
	return protocol.AIProviderStatusOK
}

// aiAllow 是每分钟 aiPerMinute 次的频率限制；超出时返回需要等待的秒数。
func aiAllow(m map[int64][]time.Time, uid int64, now time.Time) (int, bool) {
	var keep []time.Time
	for _, t := range m[uid] {
		if now.Sub(t) < time.Minute {
			keep = append(keep, t)
		}
	}
	m[uid] = keep
	if len(keep) >= aiPerMinute {
		return max(1, int((time.Minute-now.Sub(keep[0])+time.Second-1)/time.Second)), false
	}
	return 0, true
}

// ---- 错误 ----

var aiReasonMsg = map[string]string{
	protocol.AIReasonNotConfigured: "AI 助手暂不可用：单位还没有配置可用的模型，请联系管理员。",
	protocol.AIReasonNotAllowed:    "AI 助手暂不可用：这项功能还没有对你所在的部门开放。",
	protocol.AIReasonProviderDown:  "AI 服务暂时不可用，请稍后再试；聊天不受影响。",
	protocol.AIReasonQuotaExceeded: "今天的 AI 额度已用完，明天 0 点恢复。",
}

func aiUnavailable(reason string) *apiError {
	return fail(http.StatusServiceUnavailable, protocol.CodeAIUnavailable, aiReasonMsg[reason], map[string]any{"reason": reason})
}

func aiRateLimited(retry int) *apiError {
	return fail(http.StatusTooManyRequests, protocol.CodeRateLimited, "操作太频繁，请稍后再试", map[string]any{"retry_after": retry})
}

func aiNotMember() *apiError {
	return fail(http.StatusForbidden, protocol.CodeNotMember, "你不是该会话的成员", nil)
}

// aiReply 写响应；rate_limited 时按 details.retry_after 加 Retry-After 头。
func aiReply(c *gin.Context, status int, v any, e *apiError) {
	if e != nil && e.Code == protocol.CodeRateLimited {
		if n, ok := e.Details["retry_after"].(int); ok {
			c.Header("Retry-After", strconv.Itoa(n))
		}
	}
	reply(c, status, v, e)
}

// aiAdminOnly 只放行系统管理员。
func (s *Server) aiAdminOnly(c *gin.Context) {
	if !isSysadmin(s.curUser(c)) {
		reply(c, 0, nil, forbidden("只有系统管理员可以管理 AI 设置"))
		c.Abort()
		return
	}
	c.Next()
}

// ---- 模型路由 ----

// aiCand 是过滤后剩下的一个候选模型；idx 是它在过滤前候选里的位置。
type aiCand struct {
	ref aiRef
	p   *aiProvider
	idx int
}

// aiPlan 是一次调用选出的模型和排队情况。
type aiPlan struct {
	modelID  string // 用户选的，没有选为空
	cands    []aiCand
	sensIdx  int // 因敏感词被去掉的第一个公网候选的位置；没有时为 -1
	pick     int // 实际使用 cands[pick]
	queued   bool
	queuePos int
	hit      bool // 内容命中敏感词
}

// used 是实际使用的模型，结构同消息的 ai.model。
func (p *aiPlan) used() protocol.AIModelUsed {
	c := p.cands[p.pick]
	public := c.p.kind == protocol.AIProviderPublic
	return protocol.AIModelUsed{
		Name: c.ref.model, Provider: c.p.name, IsPublic: public,
		Fallback:          c.idx != 0,
		SensitiveRerouted: !public && p.sensIdx >= 0 && p.sensIdx < c.idx,
	}
}

// aiPublicOK 判断公网模型对 u 在这项能力下是否开放：总开关、能力允许、开放范围三项都满足。
func (s *Server) aiPublicOK(u *user, r *aiRoute) bool {
	if !aiSt(s).public.Enabled || !r.allowPublic {
		return false
	}
	if r.scope == protocol.AIPublicScopeAll {
		return true
	}
	for _, d := range r.depts {
		if inDepts(u, s.subDepts(d)) {
			return true
		}
	}
	return false
}

// aiUsable 判断模型能否出现在 u 的可选列表里：提供方存在、已启用、模型在列表里；公网模型还要对 u 开放。
func (s *Server) aiUsable(u *user, r *aiRoute, ref aiRef) (*aiProvider, bool) {
	p := aiSt(s).provider(ref.pid)
	if p == nil || !p.enabled || !slices.Contains(p.models, ref.model) {
		return nil, false
	}
	if p.kind == protocol.AIProviderPublic && !s.aiPublicOK(u, r) {
		return nil, false
	}
	return p, true
}

// aiOptions 是 u 在 feature 下可选的模型（GET /api/v1/ai/models 的一项）。
func (s *Server) aiOptions(u *user, feature string) []protocol.AIModelOption {
	st := aiSt(s)
	r := st.routes[feature]
	opts := []protocol.AIModelOption{}
	var def *aiRef
	for _, ref := range []*aiRef{r.primary, r.fallback} {
		if ref != nil {
			if _, ok := s.aiUsable(u, r, *ref); ok {
				def = ref
				break
			}
		}
	}
	if def == nil {
		return opts
	}
	seen := map[aiRef]bool{}
	add := func(ref aiRef, isDefault bool) {
		p, ok := s.aiUsable(u, r, ref)
		if !ok || seen[ref] {
			return
		}
		seen[ref] = true
		opts = append(opts, protocol.AIModelOption{ModelID: ref.id(), Name: ref.model, Provider: p.name,
			IsPublic: p.kind == protocol.AIProviderPublic, Default: isDefault, Available: !p.down})
	}
	add(*def, true)
	for _, ref := range r.selectable {
		add(ref, false)
	}
	return opts
}

// aiRoute 按 docs/api/http/ai.md「路由与切换」选候选模型；content 是要发出的内容，用于敏感词判断，可为空。
func (s *Server) aiRoute(u *user, feature, modelID, content string) (*aiPlan, *apiError) {
	st := aiSt(s)
	r := st.routes[feature]
	var raw []aiRef
	if modelID != "" {
		found := false
		for _, o := range s.aiOptions(u, feature) {
			if o.ModelID == modelID {
				found = true
			}
		}
		pid, name, _ := strings.Cut(modelID, ":")
		id, err := strconv.ParseInt(pid, 10, 64)
		if !found || err != nil {
			return nil, fail(http.StatusForbidden, protocol.CodeAIModelNotAllowed, "所选模型现在不能用，请重新选择模型",
				map[string]any{"model_id": modelID})
		}
		raw = append(raw, aiRef{id, name})
	}
	for _, ref := range []*aiRef{r.primary, r.fallback} {
		if ref != nil && !slices.Contains(raw, *ref) {
			raw = append(raw, *ref)
		}
	}
	if len(raw) == 0 {
		return nil, aiUnavailable(protocol.AIReasonNotConfigured)
	}
	sensitive := content != "" && s.aiSensitive(content)
	plan := &aiPlan{modelID: modelID, sensIdx: -1, hit: sensitive}
	var down, scope bool
	for i, ref := range raw {
		p := st.provider(ref.pid)
		switch {
		case p == nil || !slices.Contains(p.models, ref.model) || p.baseURL == "":
		case !p.enabled || p.down:
			down = true
		case p.kind == protocol.AIProviderPublic && !s.aiPublicOK(u, r):
			scope = true
		case p.kind == protocol.AIProviderPublic && sensitive:
			if plan.sensIdx < 0 {
				plan.sensIdx = i
			}
		default:
			plan.cands = append(plan.cands, aiCand{ref: ref, p: p, idx: i})
		}
	}
	if len(plan.cands) == 0 {
		switch {
		case plan.sensIdx >= 0:
			return nil, fail(http.StatusBadRequest, protocol.CodeAISensitiveBlocked, "该内容包含敏感信息，不能交给公网模型处理", nil)
		case down:
			return nil, aiUnavailable(protocol.AIReasonProviderDown)
		case scope:
			return nil, aiUnavailable(protocol.AIReasonNotAllowed)
		}
		return nil, aiUnavailable(protocol.AIReasonNotConfigured)
	}
	return plan, nil
}

// aiFold 换成小写和半角，去掉零宽字符，用来比较敏感词。
func aiFold(s string) string {
	return strings.ToLower(strings.Map(func(r rune) rune {
		switch {
		case r >= '！' && r <= '～':
			return r - '！' + '!'
		case r == '　':
			return ' '
		case unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, s))
}

// aiSensitive 判断内容是否命中敏感词（不区分大小写、全角半角，按子串）。
func (s *Server) aiSensitive(content string) bool {
	st := aiSt(s)
	content = aiFold(content)
	for _, w := range append(slices.Clone(st.builtin), st.custom...) {
		if strings.Contains(content, aiFold(w)) {
			return true
		}
	}
	return false
}

// aiAssign 按 on_overload 决定在哪个候选上运行或排队。
func (s *Server) aiAssign(plan *aiPlan) *apiError {
	st := aiSt(s)
	full := func(c aiCand) bool { return st.running[c.p.id] >= c.p.maxConc }
	plan.pick = 0
	if st.settings.onOverload == protocol.AIOverloadFallback {
		for i, c := range plan.cands {
			if !full(c) {
				plan.pick = i
				break
			}
		}
	}
	c := plan.cands[plan.pick]
	plan.queued = full(c)
	if plan.queued {
		if len(st.queues[c.p.id]) >= aiQueueMax {
			return fail(http.StatusServiceUnavailable, protocol.CodeAIQueueFull, "排队人数已满，请稍后再试",
				map[string]any{"retry_after": 30})
		}
		plan.queuePos = len(st.queues[c.p.id]) + 1
	}
	return nil
}

// aiPrepare 是发起任务前的全部检查：所选模型、可用、额度、排队、频率。通过时返回选好的模型，不改任何状态。
func (s *Server) aiPrepare(u *user, feature, modelID, content string) (*aiPlan, *apiError) {
	plan, e := s.aiRoute(u, feature, modelID, content)
	if e != nil {
		return nil, e
	}
	if e := s.aiCheckQuota(u.id); e != nil {
		return nil, e
	}
	if e := s.aiAssign(plan); e != nil {
		return nil, e
	}
	st := aiSt(s)
	now := s.aiNow()
	unfinished := 0
	for _, t := range st.tasks {
		if t.userID == u.id && t.finishedAt == nil {
			unfinished++
		}
	}
	if unfinished >= aiMaxUnfinished {
		return nil, aiRateLimited(5)
	}
	if retry, ok := aiAllow(st.taskStarts, u.id, now); !ok {
		return nil, aiRateLimited(retry)
	}
	return plan, nil
}

// ---- 额度 ----

func (s *Server) aiQuota(uid int64) protocol.AIQuota {
	st := aiSt(s)
	now := s.aiNow()
	today := aiDay(now)
	var used int64
	for _, r := range st.usage {
		if r.userID == uid && r.date == today {
			used += r.in + r.out
		}
	}
	limit := st.settings.dailyLimit
	pct := 100
	if used < limit {
		pct = int(used * 100 / limit) //nolint:gosec // 已确认小于 100
	}
	return protocol.AIQuota{DailyLimit: limit, Used: used, UsedPct: pct,
		ResetsAt: aiDayStart(now).Add(24 * time.Hour).UTC()}
}

func (s *Server) aiCheckQuota(uid int64) *apiError {
	q := s.aiQuota(uid)
	if q.Used < q.DailyLimit {
		return nil
	}
	aiSt(s).hits[aiHitKey{aiDay(s.aiNow()), uid}] = true
	return fail(http.StatusTooManyRequests, protocol.CodeAIQuotaExceeded, aiReasonMsg[protocol.AIReasonQuotaExceeded],
		map[string]any{"daily_limit": q.DailyLimit, "used": q.Used, "resets_at": q.ResetsAt})
}

// ---- 可用状态与可选模型 ----

func (s *Server) aiHandleStatus(c *gin.Context) {
	u := s.curUser(c)
	st := aiSt(s)
	q := s.aiQuota(u.id)
	resp := protocol.AIStatusResponse{AppID: aiAppID, Quota: q, KBSpaceCount: len(s.aiSpacesOf(u)),
		ContextRounds: st.settings.contextRounds, Features: []protocol.AIFeatureStatus{}}
	var reasons []string
	for _, f := range aiFeatures {
		fs := protocol.AIFeatureStatus{Feature: f}
		plan, e := s.aiRoute(u, f, "", "")
		switch {
		case e != nil:
			fs.Reason, _ = e.Details["reason"].(string)
		case q.Used >= q.DailyLimit:
			fs.Reason = protocol.AIReasonQuotaExceeded
		default:
			fs.Available = true
			m := plan.used()
			fs.Model = &m
			fs.MayUsePublic = s.aiMayUsePublic(u, st.routes[f])
		}
		if !fs.Available {
			fs.Msg = aiReasonMsg[fs.Reason]
			reasons = append(reasons, fs.Reason)
		}
		resp.Available = resp.Available || fs.Available
		resp.Features = append(resp.Features, fs)
	}
	if !resp.Available {
		// 各项的原因不一样时，先说自己会恢复的。
		for _, r := range []string{protocol.AIReasonQuotaExceeded, protocol.AIReasonProviderDown, protocol.AIReasonNotAllowed, protocol.AIReasonNotConfigured} {
			if slices.Contains(reasons, r) {
				resp.Reason, resp.Msg = r, aiReasonMsg[r]
				break
			}
		}
	}
	reply(c, http.StatusOK, resp, nil)
}

// aiMayUsePublic：公网对 u 开放，且路由里有已启用的公网模型。
func (s *Server) aiMayUsePublic(u *user, r *aiRoute) bool {
	if !s.aiPublicOK(u, r) {
		return false
	}
	refs := slices.Clone(r.selectable)
	for _, ref := range []*aiRef{r.primary, r.fallback} {
		if ref != nil {
			refs = append(refs, *ref)
		}
	}
	for _, ref := range refs {
		if p, ok := s.aiUsable(u, r, ref); ok && p.kind == protocol.AIProviderPublic {
			return true
		}
	}
	return false
}

func (s *Server) aiHandleModels(c *gin.Context) {
	var q protocol.AIModelsQuery
	if !bindQuery(c, &q) {
		return
	}
	if q.Feature != "" && !slices.Contains(aiFeatures, q.Feature) {
		reply(c, 0, nil, badField("feature", "invalid"))
		return
	}
	u := s.curUser(c)
	resp := protocol.AIModelsResponse{Items: []protocol.AIFeatureModels{}}
	for _, f := range aiFeatures {
		if q.Feature == "" || q.Feature == f {
			resp.Items = append(resp.Items, protocol.AIFeatureModels{Feature: f, Models: s.aiOptions(u, f)})
		}
	}
	reply(c, http.StatusOK, resp, nil)
}

// ---- AI 对话 ----

// aiOwnChat 返回 uid 的 AI 对话；不存在或不是本人的返回 nil。
func (s *Server) aiOwnChat(convID, uid int64) (*conv, *aiChat) {
	cv, ch := s.convs[convID], aiSt(s).chats[convID]
	if cv == nil || ch == nil || ch.owner != uid {
		return nil, nil
	}
	return cv, ch
}

// aiChatView 是 AI 对话的会话对象：在 convView 的基础上补 peer_app_id、title、member_count 和 hidden_seq。
func (s *Server) aiChatView(cv *conv, ch *aiChat) protocol.Conv {
	v := s.convView(cv, ch.owner)
	v.PeerAppID, v.Title, v.MemberCount = aiAppID, ch.title, 1
	if ch.deleted {
		v.HiddenSeq = ch.hiddenSeq
	}
	return v
}

func (s *Server) aiHandleChatList(c *gin.Context) {
	u := s.curUser(c)
	items := []protocol.Conv{}
	for id, ch := range aiSt(s).chats {
		cv := s.convs[id]
		n := int64(len(cv.msgs))
		if ch.owner != u.id || n == 0 || (ch.deleted && n <= ch.hiddenSeq) {
			continue
		}
		items = append(items, s.aiChatView(cv, ch))
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i].LastMsg.CreatedAt, items[j].LastMsg.CreatedAt
		if !a.Equal(b) {
			return a.After(b)
		}
		return items[i].ID > items[j].ID
	})
	pg, next, e := page(c, items)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	reply(c, http.StatusOK, protocol.AIChatListResponse{Items: pg, NextCursor: next}, nil)
}

func (s *Server) aiHandleChatCreate(c *gin.Context) {
	u := s.curUser(c)
	st := aiSt(s)
	var empty []int64
	for id, ch := range st.chats {
		if ch.owner == u.id && !ch.deleted && len(s.convs[id].msgs) == 0 {
			empty = append(empty, id)
		}
	}
	if len(empty) > 0 {
		id := slices.Min(empty)
		reply(c, http.StatusOK, s.aiChatView(s.convs[id], st.chats[id]), nil)
		return
	}
	now := s.aiNow()
	if retry, ok := aiAllow(st.chatCreates, u.id, now); !ok {
		aiReply(c, 0, nil, aiRateLimited(retry))
		return
	}
	st.chatCreates[u.id] = append(st.chatCreates[u.id], now)
	cv := s.convNewAppConv(u.id, aiAppID, "")
	ch := &aiChat{owner: u.id}
	st.chats[cv.id] = ch
	reply(c, http.StatusCreated, s.aiChatView(cv, ch), nil)
}

func (s *Server) aiHandleChatRename(c *gin.Context) {
	u := s.curUser(c)
	id, e := pathID(c, "conv_id")
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	cv, ch := s.aiOwnChat(id, u.id)
	if cv == nil {
		reply(c, 0, nil, notFoundMsg("AI 对话不存在"))
		return
	}
	var req protocol.AIChatUpdateRequest
	if !bindJSON(c, &req) {
		return
	}
	title := strings.TrimSpace(req.Title)
	switch {
	case title == "":
		reply(c, 0, nil, badField("title", "required"))
		return
	case aiRunes(title) > aiTitleMax:
		reply(c, 0, nil, badField("title", "too_long"))
		return
	}
	ch.title, ch.renamed, cv.title = title, true, title
	s.pushEvent([]int64{u.id}, protocol.AIChatUpdatedEvent{Kind: protocol.EventAIChatUpdated, ConvID: cv.id, Title: title})
	reply(c, http.StatusOK, s.aiChatView(cv, ch), nil)
}

func (s *Server) aiHandleChatDelete(c *gin.Context) {
	u := s.curUser(c)
	id, e := pathID(c, "conv_id")
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	cv, ch := s.aiOwnChat(id, u.id)
	if cv == nil {
		reply(c, 0, nil, notFoundMsg("AI 对话不存在"))
		return
	}
	maxSeq := int64(len(cv.msgs))
	if maxSeq == 0 { // 本来就不在列表里：只去掉标题，下次新建时再用
		if ch.title != "" {
			ch.title, ch.renamed, cv.title = "", false, ""
			s.pushEvent([]int64{u.id}, protocol.AIChatUpdatedEvent{Kind: protocol.EventAIChatUpdated, ConvID: cv.id})
		}
		c.Status(http.StatusNoContent)
		return
	}
	if ch.deleted && maxSeq <= ch.hiddenSeq {
		c.Status(http.StatusNoContent)
		return
	}
	ch.deleted, ch.hiddenSeq = true, maxSeq
	mem := cv.members[u.id]
	mem.hiddenSeq = maxSeq // sync.convs 按成员的 hidden_seq 隐藏，之后又有新消息时重新出现
	for _, t := range aiSt(s).tasks {
		if t.convID == cv.id && t.userID == u.id && t.finishedAt == nil {
			t.discard = true
			s.aiFinish(t, protocol.AITaskStopped, nil)
		}
	}
	s.pushEvent([]int64{u.id}, protocol.ConvSettingsEvent{Kind: protocol.EventConvSettings, ConvID: cv.id,
		Pinned: mem.pinned, Muted: mem.muted, HiddenSeq: maxSeq})
	c.Status(http.StatusNoContent)
}

// aiAutoTitle：AI 对话的第一个提问写入、对话又没重命名过时，取提问的前 20 个字作标题并推 ai_chat_updated。
func (s *Server) aiAutoTitle(cv *conv, ch *aiChat, question string) {
	if ch.renamed || ch.title != "" {
		return
	}
	ch.title = truncate(strings.Join(strings.Fields(question), " "), aiAutoTitleLen)
	cv.title = ch.title
	s.pushEvent([]int64{ch.owner}, protocol.AIChatUpdatedEvent{Kind: protocol.EventAIChatUpdated, ConvID: cv.id, Title: ch.title})
}

// aiSenderName 是消息发送人的显示名。
func (s *Server) aiSenderName(m protocol.Message) string {
	if m.SenderKind == protocol.SenderApp {
		if m.SenderID == aiAppID {
			return "AI 助手"
		}
		return fmt.Sprintf("应用 %d", m.SenderID)
	}
	if u := s.users[m.SenderID]; u != nil {
		return u.name
	}
	return "系统"
}
