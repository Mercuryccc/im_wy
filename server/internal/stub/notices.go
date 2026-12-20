package stub

// 公告：docs/api/http/notices.md 的接口桩。草稿、发布、我收到的、我发布的、详情、已读与“已阅”、阅读统计与名单、
// 一键提醒、撤回都在内存里生效，并推送 notice_new、notice_recalled、notice_state。
// 会话通知由内置应用“公告助手”（noticeAppID）在每个接收人与它的应用会话（type 为 app）里发卡片，撤回公告时卡片一并撤回。

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

const (
	noticeModule        = "notice"
	noticeAppID         = protocol.AppIDNoticeAssistant // 内置应用“公告助手”的应用 ID
	noticeTitleMax      = 60                            // 标题最多 60 字
	noticeBodyMax       = 100000                        // 净化后的正文最多 100000 字符
	noticeAttachMax     = 10                            // 附件最多 10 个
	noticeDeptMax       = 100                           // 按部门发布最多 100 个部门
	noticeUserMax       = 500                           // 指定人员最多 500 人
	noticeDraftMax      = 20                            // 每人最多 20 份草稿
	noticeBodyLimit     = 1 << 20                       // 请求体最大 1 MB
	noticeSummaryLen    = 100                           // 摘要取正文纯文本的前 100 字
	noticePublishPerMin = 5                             // 每人每分钟最多发布 5 条
	noticeRemindGap     = time.Hour                     // 同一公告 1 小时内只能提醒一次
	noticeRequestTTL    = 24 * time.Hour                // request_id 去重的时间
	noticeStatsUsers    = 6                             // 按部门汇总里每个部门列出的人数
)

var noticeUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func init() {
	registerModule(module{name: noticeModule, seed: noticeSeed, routes: noticeRoutes})
}

func noticeRoutes(s *Server, _, authed *gin.RouterGroup) {
	const g = "/api/v1/notices"
	authed.GET(g+"/compose-options", s.noticeHandleComposeOptions)
	authed.POST(g+"/scope-count", s.noticeHandleScopeCount)
	authed.GET(g+"/drafts", s.noticeHandleDrafts)
	authed.POST(g+"/drafts", s.noticeHandleDraftCreate)
	authed.GET(g+"/drafts/:draft_id", s.noticeHandleDraftGet)
	authed.PUT(g+"/drafts/:draft_id", s.noticeHandleDraftSave)
	authed.DELETE(g+"/drafts/:draft_id", s.noticeHandleDraftDelete)
	authed.POST(g, s.noticeHandlePublish)
	authed.GET(g, s.noticeHandleList)
	authed.GET(g+"/published", s.noticeHandlePublished)
	authed.GET(g+"/:notice_id", s.noticeHandleDetail)
	authed.POST(g+"/:notice_id/read", s.noticeHandleRead)
	authed.POST(g+"/:notice_id/ack", s.noticeHandleAck)
	authed.GET(g+"/:notice_id/stats", s.noticeHandleStats)
	authed.GET(g+"/:notice_id/recipients", s.noticeHandleRecipients)
	authed.POST(g+"/:notice_id/remind", s.noticeHandleRemind)
	authed.POST(g+"/:notice_id/recall", s.noticeHandleRecall)
}

// ---- 状态 ----

type noticeState struct {
	notices   map[int64]*noticeRec
	drafts    map[int64]*noticeDraft
	appConvs  map[int64]int64            // 用户 ID → 他与“公告助手”的应用会话
	requests  map[noticeReqKey]noticeReq // 发布的 request_id，24 小时内去重
	published map[int64][]time.Time      // 发布人最近一分钟内的发布时间，用于频率限制
}

type noticeReqKey struct {
	publisher int64
	requestID string
}

type noticeReq struct {
	noticeID int64
	at       time.Time
}

// noticeRec 是一条已发布的公告。
type noticeRec struct {
	id          int64
	title       string
	bodyHTML    string
	plain       string // 正文的纯文本，用于搜索
	summary     string // 纯文本的前 100 字
	important   bool
	scope       protocol.NoticeScope
	publishDept int64
	publisher   int64
	publishedAt time.Time
	attachments []protocol.NoticeAttachment
	rcpts       map[int64]*noticeRcpt // 接收人，发布时展开，之后不变
	rcptIDs     []int64               // 接收人，按用户 ID 升序
	recalledAt  *time.Time
	remindedAt  *time.Time
	cards       []msgRef // “公告助手”发出的通知和提醒卡片，撤回时一并撤回
}

// noticeRcpt 是一个接收人的阅读状态。
type noticeRcpt struct {
	readAt  *time.Time
	ackedAt *time.Time
}

type noticeDraft struct {
	id          int64
	owner       int64
	title       string
	bodyHTML    string
	plain       string
	important   bool
	scope       *protocol.NoticeScope
	publishDept int64 // 0 表示还没选
	attachments []protocol.NoticeAttachment
	createdAt   time.Time
	updatedAt   time.Time
}

// noticeStore 返回公告模块的状态。调用方持有 mu。
func noticeStore(s *Server) *noticeState {
	st := modState[noticeState](s, noticeModule)
	if st.notices == nil {
		st.notices = map[int64]*noticeRec{}
		st.drafts = map[int64]*noticeDraft{}
		st.appConvs = map[int64]int64{}
		st.requests = map[noticeReqKey]noticeReq{}
		st.published = map[int64][]time.Time{}
	}
	return st
}

func (s *Server) noticeNow() time.Time {
	return s.now().UTC().Truncate(time.Millisecond)
}

func noticeTimePtr(t time.Time) *time.Time {
	return &t
}

// ---- 示例数据 ----

// noticeSeed 装入示例公告和草稿，与 docs/api/stub.md「公告与搜索」一致。时间从接口桩启动时往前推。
func noticeSeed(s *Server) {
	st := noticeStore(s)
	start := s.now().UTC().Truncate(time.Minute)
	ago := func(d time.Duration) time.Time { return start.Add(-d) }
	type state struct{ read, ack time.Duration } // 发布后多久读、多久点“已阅”；0 表示没有
	add := func(n *noticeRec, states map[int64]state) {
		n.bodyHTML, n.plain = noticeSanitize(n.bodyHTML)
		n.summary = noticeSummaryOf(n.plain)
		n.rcptIDs = s.noticeExpand(n.scope)
		n.rcpts = map[int64]*noticeRcpt{}
		for _, id := range n.rcptIDs {
			r := &noticeRcpt{}
			if v, ok := states[id]; ok {
				r.readAt = noticeTimePtr(n.publishedAt.Add(v.read))
				if v.ack > 0 {
					r.ackedAt = noticeTimePtr(n.publishedAt.Add(v.ack))
				}
			}
			n.rcpts[id] = r
		}
		st.notices[n.id] = n
	}

	// 88：王强以综合办公室名义发给全员的重要公告，带附件 5121；王强本人未读、没点“已阅”。
	f := s.files[5121].info
	add(&noticeRec{
		id: 88, title: "元旦假期安排及值班要求", important: true,
		bodyHTML: "<p>各部门、各位同事：</p><p>元旦假期为 1 月 1 日至 1 月 3 日，共 3 天。为做好假期值班和安全工作，现将有关要求通知如下：</p>" +
			"<ol><li>请各部门于 12 月 28 日前将值班表上传至文件库“综合办公室空间 / 值班安排”。</li>" +
			"<li>值班人员须保持电话畅通，遇突发情况第一时间报告部门负责人。</li>" +
			"<li>离开办公室前请关闭电源和门窗，做好防火防盗检查。</li></ol><p>特此通知。</p>",
		scope: protocol.NoticeScope{Kind: protocol.NoticeScopeAll}, publishDept: 4, publisher: 9, publishedAt: ago(48 * time.Hour),
		attachments: []protocol.NoticeAttachment{{File: protocol.FileRef{ID: f.ID, Name: f.Name, Size: f.Size, Mime: f.Mime},
			Source: "综合办公室空间 / 值班安排"}},
	}, map[int64]state{
		21: {read: time.Minute, ack: 90 * time.Second},
		41: {read: 3 * time.Minute, ack: 4 * time.Minute},
		12: {read: 5 * time.Minute},
		19: {read: 10 * time.Minute, ack: 11 * time.Minute},
	})

	// 87：李娜发给信息技术部（含下级）的普通公告；王强已读。
	add(&noticeRec{
		id: 87, title: "新聊天工作台试点说明",
		bodyHTML: "<p>12 月 21 日起信息技术部试点新聊天工作台，试点期间旧系统照常可用。</p>" +
			"<ul><li>桌面端安装包在工作台的“下载客户端”里获取。</li><li>使用中有问题直接在部门群反馈。</li></ul>",
		scope:       protocol.NoticeScope{Kind: protocol.NoticeScopeDepts, DeptIDs: []int64{3}},
		publishDept: 3, publisher: 21, publishedAt: ago(72 * time.Hour),
	}, map[int64]state{
		21: {read: time.Minute},
		9:  {read: 20 * time.Minute},
		12: {read: 30 * time.Minute},
	})

	// 86：李娜发给张伟、吴昊后撤回的公告；接收人看不到，李娜在“我发布的”里能看到。
	recalled := &noticeRec{
		id: 86, title: "机房断电演练通知",
		bodyHTML:    "<p>本周六上午 9 点至 11 点进行机房断电演练，期间内网服务暂停。</p>",
		scope:       protocol.NoticeScope{Kind: protocol.NoticeScopeUsers, UserIDs: []int64{17, 19}},
		publishDept: 3, publisher: 21, publishedAt: ago(120 * time.Hour),
	}
	add(recalled, map[int64]state{17: {read: 5 * time.Minute}})
	recalled.recalledAt = noticeTimePtr(recalled.publishedAt.Add(15 * time.Minute))

	// 草稿 15：王强的春节公告草稿。
	body, plain := noticeSanitize("<p>各部门、各位同事：</p><p>春节假期为 2 月 16 日至 2 月 22 日，共 7 天。值班安排另行通知。</p>")
	st.drafts[15] = &noticeDraft{
		id: 15, owner: 9, title: "春节假期安排及值班要求", bodyHTML: body, plain: plain, important: true,
		scope: &protocol.NoticeScope{Kind: protocol.NoticeScopeAll}, publishDept: 4,
		attachments: []protocol.NoticeAttachment{}, createdAt: ago(24 * time.Hour), updatedAt: ago(23*time.Hour + 40*time.Minute),
	}
}

// ---- 发布身份与范围 ----

// noticePublisher 是能发布公告的人和他的发布范围。
type noticePublisher struct {
	u         *user
	all       bool    // 系统管理员：全员、任意部门和人员
	appointed []int64 // 部门管理员被任命的部门，按任命顺序
	depts     []int64 // 部门管理员的管理范围：被任命的部门及其全部下级部门
}

// noticePublisherOf 返回 u 的发布身份；既不是系统管理员也不是部门管理员时返回 forbidden。同时有两种角色的按系统管理员处理。
func (s *Server) noticePublisherOf(u *user) (*noticePublisher, *apiError) {
	p := &noticePublisher{u: u, all: isSysadmin(u)}
	if p.all {
		return p, nil
	}
	for _, r := range u.roles {
		if r.Role == protocol.AuthRoleDeptAdmin && r.Dept != nil && !slices.Contains(p.appointed, r.Dept.ID) {
			p.appointed = append(p.appointed, r.Dept.ID)
		}
	}
	if len(p.appointed) == 0 {
		return nil, forbidden("只有系统管理员和部门管理员可以发布公告")
	}
	p.depts = noticeUniq(s.adminDepts(u))
	return p, nil
}

// defaultDept 是默认的发布部门：系统管理员取本人的主部门，部门管理员取第一个被任命的部门；没有时为 0。
func (p *noticePublisher) defaultDept() int64 {
	if p.all {
		return primaryDept(p.u)
	}
	return p.appointed[0]
}

// noticeUniq 去掉重复的 ID，保留原来的顺序。
func noticeUniq(ids []int64) []int64 {
	out := []int64{}
	for _, id := range ids {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// noticeCheckScope 校验发布范围的格式，出错的字段写进 fields；返回去重后的范围。
func noticeCheckScope(sc protocol.NoticeScope, fields map[string]any) protocol.NoticeScope {
	out := protocol.NoticeScope{Kind: sc.Kind}
	switch sc.Kind {
	case protocol.NoticeScopeAll:
	case protocol.NoticeScopeDepts:
		out.DeptIDs = noticeUniq(sc.DeptIDs)
		switch {
		case len(out.DeptIDs) == 0:
			fields["scope.dept_ids"] = "required"
		case len(out.DeptIDs) > noticeDeptMax:
			fields["scope.dept_ids"] = "too_many"
		}
	case protocol.NoticeScopeUsers:
		out.UserIDs = noticeUniq(sc.UserIDs)
		switch {
		case len(out.UserIDs) == 0:
			fields["scope.user_ids"] = "required"
		case len(out.UserIDs) > noticeUserMax:
			fields["scope.user_ids"] = "too_many"
		}
	case "":
		fields["scope.kind"] = "required"
	default:
		fields["scope.kind"] = "invalid"
	}
	return out
}

// noticeScopeAllowed 检查范围里的部门、人员和发布部门是否存在（not_found），是否在 p 能发布的范围内
// （notice_scope_not_allowed，details 带超出范围的部门和人员）。sc 为 nil、publishDept 为 0 时不检查对应部分。
func (s *Server) noticeScopeAllowed(p *noticePublisher, sc *protocol.NoticeScope, publishDept int64) *apiError {
	if sc != nil {
		for _, id := range sc.DeptIDs {
			if s.depts[id] == nil {
				return notFoundMsg("发布范围里的部门不存在")
			}
		}
		for _, id := range sc.UserIDs {
			if s.users[id] == nil {
				return notFoundMsg("发布范围里的人员不存在")
			}
		}
	}
	if publishDept != 0 && s.depts[publishDept] == nil {
		return notFoundMsg("发布部门不存在")
	}
	if p.all {
		return nil
	}
	var badDepts, badUsers []int64
	if sc != nil {
		for _, id := range sc.DeptIDs {
			if !slices.Contains(p.depts, id) {
				badDepts = append(badDepts, id)
			}
		}
		for _, id := range sc.UserIDs {
			if !inDepts(s.users[id], p.depts) {
				badUsers = append(badUsers, id)
			}
		}
	}
	if publishDept != 0 && !slices.Contains(p.depts, publishDept) && !slices.Contains(badDepts, publishDept) {
		badDepts = append(badDepts, publishDept)
	}
	toAll := sc != nil && sc.Kind == protocol.NoticeScopeAll
	if !toAll && len(badDepts) == 0 && len(badUsers) == 0 {
		return nil
	}
	var d map[string]any
	if len(badDepts) > 0 || len(badUsers) > 0 {
		d = details(protocol.NoticeScopeNotAllowedDetails{DeptIDs: badDepts, UserIDs: badUsers})
	}
	msg := "只能发给你管理的部门和其中的人员，发布部门也只能选你管理的部门"
	if toAll {
		msg = "只有系统管理员可以发给全员"
	}
	return fail(http.StatusForbidden, protocol.CodeNoticeScopeNotAllowed, msg, d)
}

// noticeExpand 把发布范围展开成接收人：部门含下级，一人只算一次，已停用的不算；按用户 ID 升序。
func (s *Server) noticeExpand(sc protocol.NoticeScope) []int64 {
	var depts []int64
	for _, id := range sc.DeptIDs {
		depts = append(depts, s.subDepts(id)...)
	}
	ids := []int64{}
	for _, u := range s.sortedUsers() {
		if u.disabled {
			continue
		}
		switch {
		case sc.Kind == protocol.NoticeScopeAll,
			sc.Kind == protocol.NoticeScopeDepts && inDepts(u, depts),
			sc.Kind == protocol.NoticeScopeUsers && slices.Contains(sc.UserIDs, u.id):
			ids = append(ids, u.id)
		}
	}
	return ids
}

func (s *Server) noticeScopeDetail(sc protocol.NoticeScope) *protocol.NoticeScopeDetail {
	d := &protocol.NoticeScopeDetail{Kind: sc.Kind}
	for _, id := range sc.DeptIDs {
		d.Depts = append(d.Depts, s.deptRef(id))
	}
	for _, id := range sc.UserIDs {
		d.Users = append(d.Users, s.userRef(id))
	}
	return d
}

// ---- 内容检查 ----

// noticeContent 是检查通过的公告或草稿内容。
type noticeContent struct {
	title       string
	bodyHTML    string
	plain       string
	important   bool
	scope       *protocol.NoticeScope
	publishDept int64
	attachments []protocol.NoticeAttachment
}

// noticeCheck 按「正文」和发布规则检查内容。publish 为 true 时按发布检查（标题、正文、范围、发布部门必填），
// 否则按草稿检查（都可以为空，填了的按发布的规则检查）。
func (s *Server) noticeCheck(p *noticePublisher, title, body string, important bool, scope *protocol.NoticeScope,
	publishDept int64, attachIDs []int64, publish bool) (*noticeContent, *apiError) {
	fields := map[string]any{}
	switch {
	case publish && strings.TrimSpace(title) == "":
		fields["title"] = "required"
	case utf8.RuneCountInString(title) > noticeTitleMax:
		fields["title"] = "too_long"
	}
	bodyHTML, plain := noticeSanitize(body)
	switch {
	case utf8.RuneCountInString(bodyHTML) > noticeBodyMax:
		fields["body_html"] = "too_long"
	case publish && plain == "":
		fields["body_html"] = "required"
	}
	var sc *protocol.NoticeScope
	if scope != nil {
		v := noticeCheckScope(*scope, fields)
		sc = &v
	}
	switch {
	case publishDept < 0:
		fields["publish_dept_id"] = "invalid"
	case publish && publishDept == 0:
		fields["publish_dept_id"] = "required" // 没填，本人也没有默认的发布部门
	}
	attachIDs = noticeUniq(attachIDs)
	if len(attachIDs) > noticeAttachMax {
		fields["attachment_file_ids"] = "too_many"
	}
	if len(fields) > 0 {
		return nil, invalidRequest(fields)
	}
	if e := s.noticeScopeAllowed(p, sc, publishDept); e != nil {
		return nil, e
	}
	atts, e := s.noticeAttachments(p.u.id, attachIDs)
	if e != nil {
		return nil, e
	}
	return &noticeContent{title: title, bodyHTML: bodyHTML, plain: plain, important: important, scope: sc,
		publishDept: publishDept, attachments: atts}, nil
}

// noticeAttachments 检查附件：都要存在（not_found），并且是本人用 purpose=notice 上传的（否则 invalid_request）。
// 从文件库选择的文件（purpose=space）由文件库模块判断权限，接口桩不接受。
func (s *Server) noticeAttachments(uid int64, ids []int64) ([]protocol.NoticeAttachment, *apiError) {
	for _, id := range ids {
		if s.files[id] == nil {
			return nil, notFoundMsg("附件不存在")
		}
	}
	atts := []protocol.NoticeAttachment{}
	for _, id := range ids {
		f := s.files[id].info
		if f.Purpose != protocol.FilePurposeNotice || f.UploaderKind != protocol.SenderUser || f.UploaderID != uid {
			return nil, badField("attachment_file_ids", "not_allowed")
		}
		atts = append(atts, protocol.NoticeAttachment{File: protocol.FileRef{ID: f.ID, Name: f.Name, Size: f.Size, Mime: f.Mime}})
	}
	return atts, nil
}

// noticeSummaryOf 是纯文本的前 100 字。
func noticeSummaryOf(plain string) string {
	return truncate(plain, noticeSummaryLen)
}

// noticeReadJSON 读请求体到 v：超过 1 MB 返回 payload_too_large；为空时 v 不变。
func noticeReadJSON(c *gin.Context, v any) *apiError {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, noticeBodyLimit))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return fail(http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge, "内容太多，请求不能超过 1 MB", nil)
		}
		return invalidRequest(map[string]any{"body": "unreadable"})
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	if json.Unmarshal(body, v) != nil {
		return invalidRequest(map[string]any{"body": "invalid_json"})
	}
	return nil
}

// noticeBaseURL 是本服务器的地址，用于卡片“查看全文”的链接。
func noticeBaseURL(c *gin.Context) string {
	scheme := "http"
	if c.Request.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + c.Request.Host
}

// ---- 视图 ----

func (s *Server) noticeSummary(n *noticeRec, viewer int64) protocol.NoticeSummary {
	v := protocol.NoticeSummary{
		ID: n.id, Title: n.title, Summary: n.summary, Important: n.important, ScopeKind: n.scope.Kind,
		PublishDept: s.deptRef(n.publishDept), Publisher: s.userRef(n.publisher), PublishedAt: n.publishedAt,
		AttachmentCount: len(n.attachments),
	}
	if r := n.rcpts[viewer]; r != nil {
		v.ReadAt, v.AckedAt = r.readAt, r.ackedAt
	}
	return v
}

func (s *Server) noticeDetail(n *noticeRec, viewer int64) protocol.NoticeDetail {
	sum := s.noticeSummary(n, viewer)
	d := protocol.NoticeDetail{
		ID: n.id, Title: n.title, Summary: n.summary, BodyHTML: n.bodyHTML, Important: n.important, ScopeKind: n.scope.Kind,
		RecipientCount: len(n.rcptIDs), PublishDept: sum.PublishDept, Publisher: sum.Publisher, PublishedAt: n.publishedAt,
		Attachments: append([]protocol.NoticeAttachment{}, n.attachments...), IsRecipient: n.rcpts[viewer] != nil,
		ReadAt: sum.ReadAt, AckedAt: sum.AckedAt, PublishedByMe: n.publisher == viewer,
	}
	if d.PublishedByMe {
		d.RecalledAt = n.recalledAt
		d.Scope = s.noticeScopeDetail(n.scope)
	}
	return d
}

func (s *Server) noticeDraftView(d *noticeDraft) protocol.NoticeDraft {
	v := protocol.NoticeDraft{
		ID: d.id, Title: d.title, BodyHTML: d.bodyHTML, Important: d.important,
		Attachments: append([]protocol.NoticeAttachment{}, d.attachments...), CreatedAt: d.createdAt, UpdatedAt: d.updatedAt,
	}
	if d.scope != nil {
		v.Scope = s.noticeScopeDetail(*d.scope)
	}
	if d.publishDept != 0 {
		r := s.deptRef(d.publishDept)
		v.PublishDept = &r
	}
	return v
}

// noticeSorted 返回全部公告，按发布时间倒序。
func (s *Server) noticeSorted() []*noticeRec {
	var ns []*noticeRec
	for _, n := range noticeStore(s).notices {
		ns = append(ns, n)
	}
	sort.Slice(ns, func(i, j int) bool {
		if !ns[i].publishedAt.Equal(ns[j].publishedAt) {
			return ns[i].publishedAt.After(ns[j].publishedAt)
		}
		return ns[i].id > ns[j].id
	})
	return ns
}

// noticeByDeptName 按主部门（没有主部门的在最后）、姓名拼音排列 ids。
func (s *Server) noticeByDeptName(ids []int64) {
	key := func(id int64) (int64, string) {
		u := s.users[id]
		d := primaryDept(u)
		if d == 0 {
			d = math.MaxInt64
		}
		return d, u.pinyin
	}
	sort.SliceStable(ids, func(i, j int) bool {
		di, pi := key(ids[i])
		dj, pj := key(ids[j])
		if di != dj {
			return di < dj
		}
		if pi != pj {
			return pi < pj
		}
		return ids[i] < ids[j]
	})
}

// ---- 查找 ----

var noticeErrRecalled = &apiError{status: http.StatusGone, Error: protocol.Error{Code: protocol.CodeNoticeRecalled, Msg: "公告已撤回"}}

// noticeFor 按路径参数找 uid 能看到的公告：发布人或接收人；其他人返回 not_found。
func (s *Server) noticeFor(c *gin.Context, uid int64) (*noticeRec, *apiError) {
	id, e := pathID(c, "notice_id")
	if e != nil {
		return nil, e
	}
	n := noticeStore(s).notices[id]
	if n == nil || (n.publisher != uid && n.rcpts[uid] == nil) {
		return nil, notFoundMsg("公告不存在")
	}
	return n, nil
}

// noticeForPublisher 按路径参数找 uid 发布的公告；不是本人发布的返回 not_found。
func (s *Server) noticeForPublisher(c *gin.Context, uid int64) (*noticeRec, *apiError) {
	n, e := s.noticeFor(c, uid)
	if e == nil && n.publisher != uid {
		e = notFoundMsg("公告不存在")
	}
	return n, e
}

// noticeForRecipient 按路径参数找 uid 收到的、没有撤回的公告。
func (s *Server) noticeForRecipient(c *gin.Context, uid int64) (*noticeRec, *noticeRcpt, *apiError) {
	n, e := s.noticeFor(c, uid)
	if e != nil {
		return nil, nil, e
	}
	r := n.rcpts[uid]
	switch {
	case r == nil:
		return nil, nil, notFoundMsg("公告不存在")
	case n.recalledAt != nil:
		return nil, nil, noticeErrRecalled
	}
	return n, r, nil
}

// noticeDraftFor 按路径参数找 uid 的草稿；不存在或不是本人的返回 not_found。
func (s *Server) noticeDraftFor(c *gin.Context, uid int64) (*noticeDraft, *apiError) {
	id, e := pathID(c, "draft_id")
	if e != nil {
		return nil, e
	}
	d := noticeStore(s).drafts[id]
	if d == nil || d.owner != uid {
		return nil, notFoundMsg("草稿不存在")
	}
	return d, nil
}

// noticeFileAccess 给文件模块判断公告附件的访问权限（docs/api/http/files.md「谁能访问」）。调用方持有 mu。
// bound 为 false 表示文件既没存进草稿、也没随公告发布，由文件模块按“只有上传人”处理；
// 存进草稿的只有起草人能访问；随公告发布的，发布人总能访问，接收人在撤回前能访问。
func (s *Server) noticeFileAccess(userID, fileID int64) (bound, ok bool) {
	has := func(atts []protocol.NoticeAttachment) bool {
		for _, a := range atts {
			if a.File.ID == fileID {
				return true
			}
		}
		return false
	}
	st := noticeStore(s)
	for _, n := range st.notices {
		if has(n.attachments) {
			bound = true
			ok = ok || n.publisher == userID || (n.recalledAt == nil && n.rcpts[userID] != nil)
		}
	}
	for _, d := range st.drafts {
		if has(d.attachments) {
			bound = true
			ok = ok || d.owner == userID
		}
	}
	return bound, ok
}

// ---- 推送与卡片 ----

// noticePushState 把本人的阅读状态推给本人的其他在线终端（不含发起请求的这台）。调用方持有 mu。
func (s *Server) noticePushState(uid int64, deviceID string, noticeID int64, r *noticeRcpt) {
	f := protocol.Frame{T: protocol.FrameEventPush, D: mustJSON(protocol.NoticeStateEvent{
		Kind: protocol.EventNoticeState, NoticeID: noticeID, ReadAt: r.readAt, AckedAt: r.ackedAt})}
	for _, cn := range s.connsOf(uid) {
		if cn.deviceID != deviceID {
			cn.push(f)
		}
	}
}

// noticeAppConv 返回 uid 与“公告助手”的应用会话，没有时新建（每人一个）。调用方持有 mu。
func (s *Server) noticeAppConv(st *noticeState, uid int64) *conv {
	if c := s.convs[st.appConvs[uid]]; c != nil {
		return c
	}
	c := s.convAppConv(uid, convNoticeAppID)
	st.appConvs[uid] = c.id
	return c
}

// noticeSendCards 由“公告助手”给 userIDs 各发一张卡片（kind 为 card），推送给他们的在线终端，并记下以便撤回。调用方持有 mu。
func (s *Server) noticeSendCards(n *noticeRec, userIDs []int64, status protocol.CardStatus, baseURL string) {
	content := mustJSON(protocol.CardContent{
		Title:  n.title,
		Status: &status,
		Fields: []protocol.CardField{
			{Label: "发布部门", Value: s.deptRef(n.publishDept).Name},
			{Label: "发布人", Value: s.userRef(n.publisher).DisplayName},
			{Label: "摘要", Value: n.summary},
		},
		Buttons: []protocol.CardButton{{Text: "查看全文", URL: fmt.Sprintf("%s/notices/%d", baseURL, n.id)}},
	})
	st := noticeStore(s)
	for _, uid := range userIDs {
		c := s.noticeAppConv(st, uid)
		msg := s.newMsg(c, noticeAppID, protocol.MsgKindCard, content)
		msg.SenderKind = protocol.SenderApp
		s.appendMsg(c, msg, nil, nil)
		n.cards = append(n.cards, msgRef{convID: c.id, seq: msg.Seq})
	}
}

// noticeRecallCards 按应用撤回本应用消息的方式撤回这条公告的全部卡片：标记已撤回，并在会话里追加撤回的系统事件。调用方持有 mu。
func (s *Server) noticeRecallCards(n *noticeRec, at time.Time) {
	for _, ref := range n.cards {
		c := s.convs[ref.convID]
		if c == nil || ref.seq > int64(len(c.msgs)) || c.msgs[ref.seq-1].Recalled != nil {
			continue
		}
		m := &c.msgs[ref.seq-1]
		m.Recalled = &protocol.MsgRecalled{ByKind: protocol.SenderApp, By: noticeAppID, At: at}
		m.Content = nil
		ev := mustJSON(protocol.SystemContent{Event: protocol.SysEventRecall, ActorKind: protocol.SenderApp, ActorID: noticeAppID,
			MsgID: m.ID, MsgSenderID: noticeAppID, MsgSenderKind: protocol.SenderApp})
		sys := s.newMsg(c, 0, protocol.MsgKindSystem, ev)
		sys.SenderKind = protocol.SenderSystem
		s.appendMsg(c, sys, nil, nil)
	}
}

// ---- 处理函数：发布页 ----

func (s *Server) noticeHandleComposeOptions(c *gin.Context) {
	p, e := s.noticePublisherOf(s.curUser(c))
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	resp := protocol.NoticeComposeOptions{CanPublishAll: p.all, ScopeDepts: []protocol.DeptRef{}, PublishDepts: []protocol.DeptRef{}}
	for _, id := range p.appointed {
		resp.ScopeDepts = append(resp.ScopeDepts, s.deptRef(id))
	}
	for _, id := range p.depts {
		resp.PublishDepts = append(resp.PublishDepts, s.deptRef(id))
	}
	if id := p.defaultDept(); id != 0 {
		d := s.deptRef(id)
		resp.DefaultPublishDept = &d
	}
	for _, u := range s.users {
		if !u.disabled {
			resp.AllUserCount++
		}
	}
	reply(c, http.StatusOK, resp, nil)
}

func (s *Server) noticeHandleScopeCount(c *gin.Context) {
	p, e := s.noticePublisherOf(s.curUser(c))
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	var req protocol.NoticeScopeCountRequest
	if e := noticeReadJSON(c, &req); e != nil {
		reply(c, 0, nil, e)
		return
	}
	fields := map[string]any{}
	sc := noticeCheckScope(req.Scope, fields)
	if len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}
	if e := s.noticeScopeAllowed(p, &sc, 0); e != nil {
		reply(c, 0, nil, e)
		return
	}
	reply(c, http.StatusOK, protocol.NoticeScopeCountResponse{RecipientCount: len(s.noticeExpand(sc))}, nil)
}

// ---- 处理函数：草稿 ----

func (s *Server) noticeHandleDrafts(c *gin.Context) {
	p, e := s.noticePublisherOf(s.curUser(c))
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	var ds []*noticeDraft
	for _, d := range noticeStore(s).drafts {
		if d.owner == p.u.id {
			ds = append(ds, d)
		}
	}
	sort.Slice(ds, func(i, j int) bool {
		if !ds[i].updatedAt.Equal(ds[j].updatedAt) {
			return ds[i].updatedAt.After(ds[j].updatedAt)
		}
		return ds[i].id > ds[j].id
	})
	resp := protocol.NoticeDraftListResponse{Items: []protocol.NoticeDraftSummary{}}
	for _, d := range ds {
		v := protocol.NoticeDraftSummary{ID: d.id, Title: d.title, Summary: noticeSummaryOf(d.plain), Important: d.important,
			AttachmentCount: len(d.attachments), UpdatedAt: d.updatedAt}
		if d.scope != nil {
			v.ScopeKind = d.scope.Kind
		}
		resp.Items = append(resp.Items, v)
	}
	reply(c, http.StatusOK, resp, nil)
}

// noticeCheckDraft 读请求体并按草稿的规则检查。
func (s *Server) noticeCheckDraft(c *gin.Context, p *noticePublisher) (*noticeContent, *apiError) {
	var req protocol.NoticeDraftSaveRequest
	if e := noticeReadJSON(c, &req); e != nil {
		return nil, e
	}
	return s.noticeCheck(p, req.Title, req.BodyHTML, req.Important, req.Scope, req.PublishDeptID, req.AttachmentFileIDs, false)
}

func (d *noticeDraft) set(v *noticeContent, at time.Time) {
	d.title, d.bodyHTML, d.plain, d.important = v.title, v.bodyHTML, v.plain, v.important
	d.scope, d.publishDept, d.attachments, d.updatedAt = v.scope, v.publishDept, v.attachments, at
}

func (s *Server) noticeHandleDraftCreate(c *gin.Context) {
	p, e := s.noticePublisherOf(s.curUser(c))
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	v, e := s.noticeCheckDraft(c, p)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	st := noticeStore(s)
	n := 0
	for _, d := range st.drafts {
		if d.owner == p.u.id {
			n++
		}
	}
	if n >= noticeDraftMax {
		reply(c, 0, nil, fail(http.StatusConflict, protocol.CodeConflict,
			fmt.Sprintf("最多保存 %d 份草稿，请先删除不用的草稿", noticeDraftMax), details(protocol.NoticeDraftLimitDetails{Limit: noticeDraftMax})))
		return
	}
	now := s.noticeNow()
	d := &noticeDraft{id: s.newID(), owner: p.u.id, createdAt: now}
	d.set(v, now)
	st.drafts[d.id] = d
	reply(c, http.StatusCreated, s.noticeDraftView(d), nil)
}

func (s *Server) noticeHandleDraftGet(c *gin.Context) {
	p, e := s.noticePublisherOf(s.curUser(c))
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	d, e := s.noticeDraftFor(c, p.u.id)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	reply(c, http.StatusOK, s.noticeDraftView(d), nil)
}

func (s *Server) noticeHandleDraftSave(c *gin.Context) {
	p, e := s.noticePublisherOf(s.curUser(c))
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	d, e := s.noticeDraftFor(c, p.u.id)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	v, e := s.noticeCheckDraft(c, p)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	d.set(v, s.noticeNow())
	reply(c, http.StatusOK, s.noticeDraftView(d), nil)
}

func (s *Server) noticeHandleDraftDelete(c *gin.Context) {
	p, e := s.noticePublisherOf(s.curUser(c))
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	if d, e := s.noticeDraftFor(c, p.u.id); e == nil {
		delete(noticeStore(s).drafts, d.id)
	}
	c.Status(http.StatusNoContent)
}

// ---- 处理函数：发布 ----

// noticeRateLimit 检查发布频率（每人每分钟 5 条）；超过时返回 rate_limited 和需要等待的秒数。
func (st *noticeState) noticeRateLimit(uid int64, now time.Time) (int, *apiError) {
	var recent []time.Time
	for _, t := range st.published[uid] {
		if now.Sub(t) < time.Minute {
			recent = append(recent, t)
		}
	}
	st.published[uid] = recent
	if len(recent) < noticePublishPerMin {
		return 0, nil
	}
	wait := int((recent[0].Add(time.Minute).Sub(now) + time.Second - 1) / time.Second)
	return wait, fail(http.StatusTooManyRequests, protocol.CodeRateLimited,
		fmt.Sprintf("发布过于频繁，每分钟最多发布 %d 条，请 %d 秒后再试", noticePublishPerMin, wait), nil)
}

func (s *Server) noticeHandlePublish(c *gin.Context) {
	p, e := s.noticePublisherOf(s.curUser(c))
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	var req protocol.NoticeCreateRequest
	if e := noticeReadJSON(c, &req); e != nil {
		reply(c, 0, nil, e)
		return
	}
	st := noticeStore(s)
	now := s.noticeNow()
	key := noticeReqKey{publisher: p.u.id, requestID: req.RequestID}
	if req.RequestID != "" {
		if !noticeUUID.MatchString(req.RequestID) {
			reply(c, 0, nil, badField("request_id", "invalid"))
			return
		}
		if r, ok := st.requests[key]; ok && now.Sub(r.at) < noticeRequestTTL {
			reply(c, http.StatusCreated, s.noticeDetail(st.notices[r.noticeID], p.u.id), nil)
			return
		}
	}
	if wait, e := st.noticeRateLimit(p.u.id, now); e != nil {
		c.Header("Retry-After", strconv.Itoa(wait))
		reply(c, 0, nil, e)
		return
	}
	publishDept := req.PublishDeptID
	if publishDept == 0 {
		publishDept = p.defaultDept()
	}
	v, e := s.noticeCheck(p, req.Title, req.BodyHTML, req.Important, &req.Scope, publishDept, req.AttachmentFileIDs, true)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	if req.DraftID != 0 {
		if d := st.drafts[req.DraftID]; d == nil || d.owner != p.u.id {
			reply(c, 0, nil, notFoundMsg("草稿不存在，可能已在其他终端发布或删除"))
			return
		}
	}
	rcptIDs := s.noticeExpand(*v.scope)
	if len(rcptIDs) == 0 {
		reply(c, 0, nil, badField("scope", "no_recipients"))
		return
	}

	n := &noticeRec{
		id: s.newID(), title: v.title, bodyHTML: v.bodyHTML, plain: v.plain, summary: noticeSummaryOf(v.plain),
		important: v.important, scope: *v.scope, publishDept: v.publishDept, publisher: p.u.id, publishedAt: now,
		attachments: v.attachments, rcpts: map[int64]*noticeRcpt{}, rcptIDs: rcptIDs,
	}
	for _, id := range rcptIDs {
		n.rcpts[id] = &noticeRcpt{}
	}
	st.notices[n.id] = n
	delete(st.drafts, req.DraftID)
	if req.RequestID != "" {
		st.requests[key] = noticeReq{noticeID: n.id, at: now}
	}
	st.published[p.u.id] = append(st.published[p.u.id], now)

	s.pushEvent(rcptIDs, protocol.NoticeNewEvent{Kind: protocol.EventNoticeNew, Notice: s.noticeSummary(n, 0)})
	status := protocol.CardStatus{Text: "公告", Tone: protocol.ToneInfo}
	if n.important {
		status = protocol.CardStatus{Text: "重要公告", Tone: protocol.ToneWarn}
	}
	s.noticeSendCards(n, rcptIDs, status, noticeBaseURL(c))
	reply(c, http.StatusCreated, s.noticeDetail(n, p.u.id), nil)
}

// ---- 处理函数：接收 ----

func (s *Server) noticeHandleList(c *gin.Context) {
	uid := s.curUser(c).id
	filter := c.Query("filter")
	switch filter {
	case "":
		filter = protocol.NoticeFilterAll
	case protocol.NoticeFilterAll, protocol.NoticeFilterUnread, protocol.NoticeFilterUnacked:
	default:
		reply(c, 0, nil, badField("filter", "invalid"))
		return
	}
	var resp protocol.NoticeListResponse
	var items []protocol.NoticeSummary
	for _, n := range s.noticeSorted() {
		r := n.rcpts[uid]
		if r == nil || n.recalledAt != nil {
			continue
		}
		unacked := n.important && r.ackedAt == nil
		if r.readAt == nil {
			resp.UnreadCount++
		}
		if unacked {
			resp.UnackedCount++
		}
		if (filter == protocol.NoticeFilterUnread && r.readAt != nil) || (filter == protocol.NoticeFilterUnacked && !unacked) {
			continue
		}
		items = append(items, s.noticeSummary(n, uid))
	}
	var e *apiError
	if resp.Items, resp.NextCursor, e = page(c, items); e != nil {
		reply(c, 0, nil, e)
		return
	}
	reply(c, http.StatusOK, resp, nil)
}

func (s *Server) noticeHandlePublished(c *gin.Context) {
	p, e := s.noticePublisherOf(s.curUser(c))
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	var items []protocol.NoticePublishedItem
	for _, n := range s.noticeSorted() {
		if n.publisher != p.u.id {
			continue
		}
		v := protocol.NoticePublishedItem{ID: n.id, Title: n.title, Important: n.important, ScopeKind: n.scope.Kind,
			PublishDept: s.deptRef(n.publishDept), PublishedAt: n.publishedAt, RecalledAt: n.recalledAt, RecipientCount: len(n.rcptIDs)}
		for _, r := range n.rcpts {
			if r.readAt != nil {
				v.ReadCount++
			}
			if r.ackedAt != nil {
				v.AckedCount++
			}
		}
		items = append(items, v)
	}
	var resp protocol.NoticePublishedResponse
	if resp.Items, resp.NextCursor, e = page(c, items); e != nil {
		reply(c, 0, nil, e)
		return
	}
	reply(c, http.StatusOK, resp, nil)
}

func (s *Server) noticeHandleDetail(c *gin.Context) {
	uid := s.curUser(c).id
	n, e := s.noticeFor(c, uid)
	if e == nil && n.publisher != uid && n.recalledAt != nil {
		e = noticeErrRecalled
	}
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	reply(c, http.StatusOK, s.noticeDetail(n, uid), nil)
}

func (s *Server) noticeHandleRead(c *gin.Context) {
	s.noticeMark(c, false)
}

func (s *Server) noticeHandleAck(c *gin.Context) {
	s.noticeMark(c, true)
}

// noticeMark 标记已读；ack 为 true 时同时点“已阅”。重复调用保留第一次的时间，有变化时推 notice_state 给本人的其他终端。
func (s *Server) noticeMark(c *gin.Context, ack bool) {
	sess := curSession(c)
	n, r, e := s.noticeForRecipient(c, sess.userID)
	if e == nil && ack && !n.important {
		e = badField("notice_id", "not_important")
	}
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	now := s.noticeNow()
	changed := false
	if r.readAt == nil {
		r.readAt, changed = noticeTimePtr(now), true
	}
	if ack && r.ackedAt == nil {
		r.ackedAt, changed = noticeTimePtr(now), true
	}
	if changed {
		s.noticePushState(sess.userID, sess.deviceID, n.id, r)
	}
	reply(c, http.StatusOK, protocol.NoticeReadResponse{ReadAt: *r.readAt, AckedAt: r.ackedAt}, nil)
}

// ---- 处理函数：发布人管理 ----

func (s *Server) noticeHandleStats(c *gin.Context) {
	n, e := s.noticeForPublisher(c, s.curUser(c).id)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	resp := protocol.NoticeStats{NoticeID: n.id, RecipientCount: len(n.rcptIDs), UnreadByDept: []protocol.NoticeDeptUnread{},
		LastRemindedAt: n.remindedAt, RecalledAt: n.recalledAt, UpdatedAt: s.noticeNow()}
	if n.recalledAt != nil {
		resp.UpdatedAt = *n.recalledAt // 撤回后统计停在撤回时刻
	}
	ids := slices.Clone(n.rcptIDs)
	s.noticeByDeptName(ids)
	groups := map[int64]int{} // 主部门 → UnreadByDept 里的下标
	for _, id := range ids {
		r := n.rcpts[id]
		if r.ackedAt != nil {
			resp.AckedCount++
		}
		if r.readAt != nil {
			resp.ReadCount++
			continue
		}
		resp.UnreadCount++
		d := primaryDept(s.users[id])
		i, ok := groups[d]
		if !ok {
			ref := protocol.DeptRef{ID: 0, Name: "未分配部门"}
			if d != 0 {
				ref = s.deptRef(d)
			}
			i = len(resp.UnreadByDept)
			groups[d] = i
			resp.UnreadByDept = append(resp.UnreadByDept, protocol.NoticeDeptUnread{Dept: ref, Users: []protocol.UserRef{}})
		}
		g := &resp.UnreadByDept[i]
		g.Count++
		if len(g.Users) < noticeStatsUsers {
			g.Users = append(g.Users, s.userRef(id))
		}
	}
	// 人数多的在前；人数相同时保持部门顺序（没有主部门的在最后）。
	sort.SliceStable(resp.UnreadByDept, func(i, j int) bool { return resp.UnreadByDept[i].Count > resp.UnreadByDept[j].Count })
	reply(c, http.StatusOK, resp, nil)
}

func (s *Server) noticeHandleRecipients(c *gin.Context) {
	n, e := s.noticeForPublisher(c, s.curUser(c).id)
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	status := c.Query("status")
	fields := map[string]any{}
	switch status {
	case protocol.NoticeRecipientRead, protocol.NoticeRecipientUnread, protocol.NoticeRecipientUnacked:
	case "":
		fields["status"] = "required"
	default:
		fields["status"] = "invalid"
	}
	var deptID *int64 // 不传表示全部；0 表示没有主部门的人
	if v := c.Query("dept_id"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id < 0 {
			fields["dept_id"] = "invalid"
		}
		deptID = &id
	}
	if len(fields) > 0 {
		reply(c, 0, nil, invalidRequest(fields))
		return
	}
	var ids []int64
	for _, id := range n.rcptIDs {
		r := n.rcpts[id]
		keep := false
		switch status {
		case protocol.NoticeRecipientRead:
			keep = r.readAt != nil
		case protocol.NoticeRecipientUnread:
			keep = r.readAt == nil
		case protocol.NoticeRecipientUnacked:
			keep = n.important && r.ackedAt == nil
		}
		if keep && (deptID == nil || primaryDept(s.users[id]) == *deptID) {
			ids = append(ids, id)
		}
	}
	if status == protocol.NoticeRecipientRead {
		sort.SliceStable(ids, func(i, j int) bool {
			a, b := n.rcpts[ids[i]].readAt, n.rcpts[ids[j]].readAt
			if !a.Equal(*b) {
				return a.Before(*b)
			}
			return ids[i] < ids[j]
		})
	} else {
		s.noticeByDeptName(ids)
	}
	items := make([]protocol.NoticeRecipient, 0, len(ids))
	for _, id := range ids {
		r := n.rcpts[id]
		v := protocol.NoticeRecipient{User: s.userRef(id), ReadAt: r.readAt, AckedAt: r.ackedAt}
		if d := primaryDept(s.users[id]); d != 0 {
			ref := s.deptRef(d)
			v.Dept = &ref
		}
		items = append(items, v)
	}
	var resp protocol.NoticeRecipientsResponse
	if resp.Items, resp.NextCursor, e = page(c, items); e != nil {
		reply(c, 0, nil, e)
		return
	}
	reply(c, http.StatusOK, resp, nil)
}

func (s *Server) noticeHandleRemind(c *gin.Context) {
	n, e := s.noticeForPublisher(c, s.curUser(c).id)
	if e == nil && n.recalledAt != nil {
		e = noticeErrRecalled
	}
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	now := s.noticeNow()
	if n.remindedAt != nil && now.Sub(*n.remindedAt) < noticeRemindGap {
		wait := int((n.remindedAt.Add(noticeRemindGap).Sub(now) + time.Second - 1) / time.Second)
		c.Header("Retry-After", strconv.Itoa(wait))
		reply(c, 0, nil, fail(http.StatusTooManyRequests, protocol.CodeRateLimited, "1 小时内已经提醒过，请稍后再试",
			details(protocol.NoticeRemindLimitedDetails{LastRemindedAt: *n.remindedAt})))
		return
	}
	var unread []int64
	for _, id := range n.rcptIDs {
		if n.rcpts[id].readAt == nil {
			unread = append(unread, id)
		}
	}
	if len(unread) > 0 {
		s.noticeSendCards(n, unread, protocol.CardStatus{Text: "提醒", Tone: protocol.ToneWarn}, noticeBaseURL(c))
		n.remindedAt = noticeTimePtr(now)
	}
	reply(c, http.StatusOK, protocol.NoticeRemindResponse{RemindedCount: len(unread), RemindedAt: now}, nil)
}

func (s *Server) noticeHandleRecall(c *gin.Context) {
	uid := s.curUser(c).id
	n, e := s.noticeForPublisher(c, uid)
	if e == nil && n.recalledAt != nil {
		e = noticeErrRecalled
	}
	if e != nil {
		reply(c, 0, nil, e)
		return
	}
	now := s.noticeNow()
	n.recalledAt = noticeTimePtr(now)
	s.noticeRecallCards(n, now)
	s.pushEvent(n.rcptIDs, protocol.NoticeRecalledEvent{Kind: protocol.EventNoticeRecalled, NoticeID: n.id})
	reply(c, http.StatusOK, s.noticeDetail(n, uid), nil)
}
