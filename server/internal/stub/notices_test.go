package stub

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

// noticeClock 让 s.now 停在当前时间，返回的函数在 mu 内把它往后拨；在 newTestServer 的 opts 里调用。
func noticeClock(s *Server, advance *func(time.Duration)) {
	at := time.Now()
	s.now = func() time.Time { return at }
	*advance = func(d time.Duration) {
		s.mu.Lock()
		at = at.Add(d)
		s.mu.Unlock()
	}
}

func noticeToken(t *testing.T, srv *httptest.Server, username string) string {
	t.Helper()
	return login(t, srv, username, protocol.PlatformWindows).AccessToken
}

func noticeIDs(items []protocol.NoticeSummary) string {
	var ids []int64
	for _, v := range items {
		ids = append(ids, v.ID)
	}
	return fmt.Sprint(ids)
}

func noticeUserIDs(items []protocol.NoticeRecipient) string {
	var ids []int64
	for _, v := range items {
		ids = append(ids, v.User.ID)
	}
	return fmt.Sprint(ids)
}

// noticeOK 检查 HTTP 状态并解出响应。
func noticeOK[T any](t *testing.T, r result, status int) T {
	t.Helper()
	if r.status != status {
		t.Fatalf("got %d %s, want %d", r.status, r.body, status)
	}
	return decode[T](t, r.body)
}

func TestNoticeSanitize(t *testing.T) {
	for _, tc := range []struct{ in, html, text string }{
		{`<p>你好&nbsp;<b>世界</b></p>`, "<p>你好 <b>世界</b></p>", "你好 世界"},
		{`<P CLASS="x" style="color:red" onclick="f()">A</P>`, `<p>A</p>`, "A"},
		{`<script>bad("</p>")</script><style>p{}</style>ok`, `ok`, "ok"},
		{`<a href="javascript:x()">x</a><a href=https://a.b/c?d=1&amp;e=2 onclick=z>y</a>`,
			`x<a href="https://a.b/c?d=1&amp;e=2" rel="noopener noreferrer" target="_blank">y</a>`, "xy"},
		{`<ol start="3" type="a"><li>一</li></ol>`, `<ol start="3"><li>一</li></ol>`, "一"},
		{`<table><tr><td colspan="2" rowspan="x">c</td></tr></table>`, `<table><tr><td colspan="2">c</td></tr></table>`, "c"},
		{`1 < 2 & 3 > 2`, `1 &lt; 2 &amp; 3 &gt; 2`, "1 < 2 & 3 > 2"},
		{`<!-- 注释 --><img src=x onerror=alert(1)><br/>a<hr>`, `<br>a<hr>`, "a"},
		{`<div><span>保留文字</span></div><h1>标题</h1>`, `保留文字标题`, "保留文字标题"},
		{"<p>a</p>\n\n<p>b</p>", "<p>a</p>\n\n<p>b</p>", "a b"},
		{`<p>没有结束`, `<p>没有结束`, "没有结束"},
		{`尾巴<a href="https://x`, `尾巴`, "尾巴"},
	} {
		html, text := noticeSanitize(tc.in)
		if html != tc.html || text != tc.text {
			t.Errorf("noticeSanitize(%q) = %q, %q; want %q, %q", tc.in, html, text, tc.html, tc.text)
		}
	}
}

func TestNoticeReadJSONLimits(t *testing.T) {
	gin.SetMode(gin.ReleaseMode) // 与 httpapi.NewRouter 相同，不打印调试模式的提示
	ctx := func(body string) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/notices", strings.NewReader(body))
		return c
	}
	var req protocol.NoticeCreateRequest
	e := noticeReadJSON(ctx(`{"title":"`+strings.Repeat("x", noticeBodyLimit)+`"}`), &req)
	if e == nil || e.status != http.StatusRequestEntityTooLarge || e.Code != protocol.CodePayloadTooLarge {
		t.Fatalf("too large: %+v", e)
	}
	if e := noticeReadJSON(ctx(""), &req); e != nil {
		t.Fatalf("empty body: %+v", e)
	}
	if e := noticeReadJSON(ctx("{"), &req); e == nil || e.Code != protocol.CodeInvalidRequest {
		t.Fatalf("bad json: %+v", e)
	}
}

func TestNoticeComposeOptionsAndScopeCount(t *testing.T) {
	_, srv := newTestServer(t)
	wang, li, zhang := noticeToken(t, srv, "IT0021"), noticeToken(t, srv, "IT0002"), noticeToken(t, srv, "IT0012")
	const opts = "/api/v1/notices/compose-options"

	r := call(t, srv, http.MethodGet, opts, wang, "", nil)
	o := noticeOK[protocol.NoticeComposeOptions](t, r, http.StatusOK)
	if !o.CanPublishAll || o.DefaultPublishDept == nil || o.DefaultPublishDept.ID != 3 || o.AllUserCount != 8 ||
		!strings.Contains(string(r.body), `"scope_depts":[],"publish_depts":[]`) {
		t.Fatalf("sysadmin options = %s", r.body)
	}
	o = noticeOK[protocol.NoticeComposeOptions](t, call(t, srv, http.MethodGet, opts, li, "", nil), http.StatusOK)
	if o.CanPublishAll || fmt.Sprint(o.ScopeDepts) != "[{3 信息技术部}]" || fmt.Sprint(o.PublishDepts) != "[{3 信息技术部} {32 运维组} {33 网络与安全组}]" ||
		o.DefaultPublishDept == nil || o.DefaultPublishDept.ID != 3 {
		t.Fatalf("dept admin options = %+v", o)
	}
	apiErr(t, call(t, srv, http.MethodGet, opts, zhang, "", nil), http.StatusForbidden, protocol.CodeForbidden)

	count := func(token string, sc protocol.NoticeScope) result {
		return call(t, srv, http.MethodPost, "/api/v1/notices/scope-count", token, "", protocol.NoticeScopeCountRequest{Scope: sc})
	}
	all := protocol.NoticeScope{Kind: protocol.NoticeScopeAll}
	depts := func(ids ...int64) protocol.NoticeScope {
		return protocol.NoticeScope{Kind: protocol.NoticeScopeDepts, DeptIDs: ids}
	}
	users := func(ids ...int64) protocol.NoticeScope {
		return protocol.NoticeScope{Kind: protocol.NoticeScopeUsers, UserIDs: ids}
	}
	for _, tc := range []struct {
		token string
		sc    protocol.NoticeScope
		want  int
	}{
		{wang, all, 8},
		{wang, depts(3), 6},        // 含下级部门，陈静已停用不算
		{wang, depts(32, 3, 3), 6}, // 一人只算一次
		{wang, users(17, 35, 17), 1},
		{li, depts(33), 1},
		{li, users(17, 19, 21), 3},
	} {
		if got := noticeOK[protocol.NoticeScopeCountResponse](t, count(tc.token, tc.sc), http.StatusOK); got.RecipientCount != tc.want {
			t.Errorf("scope %+v: count = %d, want %d", tc.sc, got.RecipientCount, tc.want)
		}
	}
	apiErr(t, count(li, all), http.StatusForbidden, protocol.CodeNoticeScopeNotAllowed)
	if e := apiErr(t, count(li, depts(7, 32)), http.StatusForbidden, protocol.CodeNoticeScopeNotAllowed); fmt.Sprint(e.Details["dept_ids"]) != "[7]" {
		t.Fatalf("details = %v", e.Details)
	}
	if e := apiErr(t, count(li, users(41, 17)), http.StatusForbidden, protocol.CodeNoticeScopeNotAllowed); fmt.Sprint(e.Details["user_ids"]) != "[41]" {
		t.Fatalf("details = %v", e.Details)
	}
	apiErr(t, count(wang, depts(999)), http.StatusNotFound, protocol.CodeNotFound)
	if e := apiErr(t, count(wang, protocol.NoticeScope{Kind: "everyone"}), http.StatusBadRequest, protocol.CodeInvalidRequest); fmt.Sprint(e.Details["fields"]) != "map[scope.kind:invalid]" {
		t.Fatalf("details = %v", e.Details)
	}
	apiErr(t, count(wang, depts()), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, count(zhang, all), http.StatusForbidden, protocol.CodeForbidden)
}

func TestNoticeLists(t *testing.T) {
	_, srv := newTestServer(t)
	wang, li, zhang, wu := noticeToken(t, srv, "IT0021"), noticeToken(t, srv, "IT0002"), noticeToken(t, srv, "IT0012"), noticeToken(t, srv, "BW0051")
	list := func(token, query string) result {
		return call(t, srv, http.MethodGet, "/api/v1/notices"+query, token, "", nil)
	}

	l := noticeOK[protocol.NoticeListResponse](t, list(wang, ""), http.StatusOK)
	if noticeIDs(l.Items) != "[88 87]" || l.UnreadCount != 1 || l.UnackedCount != 1 || l.NextCursor != "" {
		t.Fatalf("王强的公告 = %+v", l)
	}
	n88, n87 := l.Items[0], l.Items[1]
	if n88.ReadAt != nil || n88.AckedAt != nil || !n88.Important || n88.AttachmentCount != 1 || n88.PublishDept.Name != "综合办公室" ||
		n88.Publisher.DisplayName != "王强" || n88.ScopeKind != protocol.NoticeScopeAll || !strings.HasPrefix(n88.Summary, "各部门、各位同事：元旦假期为") {
		t.Fatalf("88 = %+v", n88)
	}
	if n87.ReadAt == nil || n87.ScopeKind != protocol.NoticeScopeDepts || n87.Summary != "12 月 21 日起信息技术部试点新聊天工作台，试点期间旧系统照常可用。桌面端安装包在工作台的“下载客户端”里获取。使用中有问题直接在部门群反馈。" {
		t.Fatalf("87 = %+v", n87)
	}
	for query, want := range map[string]string{"?filter=unread": "[88]", "?filter=unacked": "[88]", "?filter=all&limit=1": "[88]"} {
		if got := noticeOK[protocol.NoticeListResponse](t, list(wang, query), http.StatusOK); noticeIDs(got.Items) != want {
			t.Errorf("%s = %s, want %s", query, noticeIDs(got.Items), want)
		}
	}
	first := noticeOK[protocol.NoticeListResponse](t, list(wang, "?limit=1"), http.StatusOK)
	next := noticeOK[protocol.NoticeListResponse](t, list(wang, "?limit=1&cursor="+first.NextCursor), http.StatusOK)
	if first.NextCursor == "" || noticeIDs(next.Items) != "[87]" || next.NextCursor != "" {
		t.Fatalf("pages: %+v, %+v", first, next)
	}
	apiErr(t, list(wang, "?filter=new"), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, list(wang, "?limit=201"), http.StatusBadRequest, protocol.CodeInvalidRequest)

	if got := noticeOK[protocol.NoticeListResponse](t, list(wu, ""), http.StatusOK); noticeIDs(got.Items) != "[88]" {
		t.Fatalf("吴刚只收到全员公告：%+v", got)
	}
	if got := noticeOK[protocol.NoticeListResponse](t, list(zhang, ""), http.StatusOK); noticeIDs(got.Items) != "[88 87]" {
		t.Fatalf("撤回的 86 不出现：%+v", got)
	}

	p := noticeOK[protocol.NoticePublishedResponse](t, call(t, srv, http.MethodGet, "/api/v1/notices/published", li, "", nil), http.StatusOK)
	if len(p.Items) != 2 || p.Items[0].ID != 87 || p.Items[0].RecipientCount != 6 || p.Items[0].ReadCount != 3 || p.Items[0].RecalledAt != nil ||
		p.Items[1].ID != 86 || p.Items[1].RecalledAt == nil || p.Items[1].ReadCount != 1 {
		t.Fatalf("李娜发布的 = %+v", p)
	}
	apiErr(t, call(t, srv, http.MethodGet, "/api/v1/notices/published", zhang, "", nil), http.StatusForbidden, protocol.CodeForbidden)
}

func TestNoticeDetailStatsAndRecipients(t *testing.T) {
	_, srv := newTestServer(t)
	wang, li, zhang, wu := noticeToken(t, srv, "IT0021"), noticeToken(t, srv, "IT0002"), noticeToken(t, srv, "IT0012"), noticeToken(t, srv, "BW0051")
	get := func(token, path string) result {
		return call(t, srv, http.MethodGet, "/api/v1/notices/"+path, token, "", nil)
	}

	d := noticeOK[protocol.NoticeDetail](t, get(wang, "87"), http.StatusOK)
	if d.PublishedByMe || d.Scope != nil || !d.IsRecipient || d.ReadAt == nil || d.RecipientCount != 6 || d.RecalledAt != nil {
		t.Fatalf("接收人看 87 = %+v", d)
	}
	d = noticeOK[protocol.NoticeDetail](t, get(li, "87"), http.StatusOK)
	if !d.PublishedByMe || d.Scope == nil || fmt.Sprint(d.Scope.Depts) != "[{3 信息技术部}]" || !d.IsRecipient {
		t.Fatalf("发布人看 87 = %+v", d)
	}
	d = noticeOK[protocol.NoticeDetail](t, get(wang, "88"), http.StatusOK)
	if len(d.Attachments) != 1 || d.Attachments[0].File.ID != 5121 || d.Attachments[0].Source != "综合办公室空间 / 值班安排" ||
		!strings.Contains(d.BodyHTML, "<ol><li>请各部门于 12 月 28 日前") || d.Scope == nil || d.Scope.Kind != protocol.NoticeScopeAll {
		t.Fatalf("88 = %+v", d)
	}
	apiErr(t, get(wu, "87"), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, get(wang, "9999"), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, get(zhang, "86"), http.StatusGone, protocol.CodeNoticeRecalled)
	if d := noticeOK[protocol.NoticeDetail](t, get(li, "86"), http.StatusOK); d.RecalledAt == nil {
		t.Fatalf("发布人看撤回的 86 = %+v", d)
	}

	st := noticeOK[protocol.NoticeStats](t, get(wang, "88/stats"), http.StatusOK)
	if st.RecipientCount != 8 || st.ReadCount != 4 || st.UnreadCount != 4 || st.AckedCount != 3 || st.LastRemindedAt != nil ||
		fmt.Sprint(st.UnreadByDept) != "[{{3 信息技术部} 2 [{31 刘洋} {9 王强}]} {{7 保卫处} 1 [{51 吴刚}]} {{32 运维组} 1 [{17 张伟}]}]" {
		t.Fatalf("stats = %+v", st)
	}
	apiErr(t, get(li, "88/stats"), http.StatusNotFound, protocol.CodeNotFound)

	for query, want := range map[string]string{
		"?status=read":              "[21 41 12 19]", // 按阅读时间
		"?status=unread":            "[31 9 51 17]",  // 按部门、姓名
		"?status=unacked":           "[31 9 12 51 17]",
		"?status=unread&dept_id=3":  "[31 9]",
		"?status=unread&dept_id=99": "[]",
	} {
		got := noticeOK[protocol.NoticeRecipientsResponse](t, get(wang, "88/recipients"+query), http.StatusOK)
		if noticeUserIDs(got.Items) != want {
			t.Errorf("%s = %s, want %s", query, noticeUserIDs(got.Items), want)
		}
	}
	if got := noticeOK[protocol.NoticeRecipientsResponse](t, get(wang, "88/recipients?status=read&limit=3"), http.StatusOK); len(got.Items) != 3 ||
		got.NextCursor == "" || got.Items[0].Dept == nil || got.Items[0].Dept.ID != 3 || got.Items[0].AckedAt == nil {
		t.Fatalf("page = %+v", got)
	}
	// dept_id=0 只看没有主部门的人（示例人员都有主部门），不传是全部。
	if got := noticeOK[protocol.NoticeRecipientsResponse](t, get(wang, "88/recipients?status=unread&dept_id=0"), http.StatusOK); len(got.Items) != 0 {
		t.Fatalf("no primary dept = %+v", got)
	}
	apiErr(t, get(wang, "88/recipients"), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, get(wang, "88/recipients?status=all"), http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, get(li, "88/recipients?status=read"), http.StatusNotFound, protocol.CodeNotFound)

	e := apiErr(t, call(t, srv, http.MethodPost, "/api/v1/notices/87/ack", wang, "", nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
	if fmt.Sprint(e.Details["fields"]) != "map[notice_id:not_important]" {
		t.Fatalf("details = %v", e.Details)
	}
}

func TestNoticeReadAckAndState(t *testing.T) {
	_, srv := newTestServer(t)
	l := login(t, srv, "IT0021", protocol.PlatformWindows)
	other := connect(t, srv, "IT0021", protocol.PlatformAndroid) // 王强的另一台终端
	post := func(token, path string) result {
		return call(t, srv, http.MethodPost, "/api/v1/notices/"+path, token, "", nil)
	}
	state := func() protocol.NoticeStateEvent {
		t.Helper()
		f := other.read()
		ev := decode[protocol.NoticeStateEvent](t, f.D)
		if f.T != protocol.FrameEventPush || ev.Kind != protocol.EventNoticeState || ev.NoticeID != 88 {
			t.Fatalf("notice_state = %+v", f)
		}
		return ev
	}

	r := noticeOK[protocol.NoticeReadResponse](t, post(l.AccessToken, "88/read"), http.StatusOK)
	if r.ReadAt.IsZero() || r.AckedAt != nil {
		t.Fatalf("read = %+v", r)
	}
	if ev := state(); ev.ReadAt == nil || !ev.ReadAt.Equal(r.ReadAt) || ev.AckedAt != nil {
		t.Fatalf("state = %+v", ev)
	}
	again := noticeOK[protocol.NoticeReadResponse](t, post(l.AccessToken, "88/read"), http.StatusOK)
	if !again.ReadAt.Equal(r.ReadAt) {
		t.Fatalf("read_at changed: %v → %v", r.ReadAt, again.ReadAt)
	}
	other.write(`{"t":"ping"}`) // 重复已读没有变化，不推送
	if f := other.read(); f.T != protocol.FramePong {
		t.Fatalf("unexpected push: %+v", f)
	}

	a := noticeOK[protocol.NoticeReadResponse](t, post(l.AccessToken, "88/ack"), http.StatusOK)
	if a.AckedAt == nil || !a.ReadAt.Equal(r.ReadAt) {
		t.Fatalf("ack = %+v", a)
	}
	if ev := state(); ev.AckedAt == nil {
		t.Fatalf("state = %+v", ev)
	}
	lst := noticeOK[protocol.NoticeListResponse](t, call(t, srv, http.MethodGet, "/api/v1/notices", l.AccessToken, "", nil), http.StatusOK)
	if lst.UnreadCount != 0 || lst.UnackedCount != 0 {
		t.Fatalf("counts = %+v", lst)
	}

	apiErr(t, post(noticeToken(t, srv, "IT0012"), "86/read"), http.StatusGone, protocol.CodeNoticeRecalled)
	apiErr(t, post(noticeToken(t, srv, "BW0051"), "87/read"), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, post(noticeToken(t, srv, "BW0051"), "abc/ack"), http.StatusNotFound, protocol.CodeNotFound)
}

func TestNoticePublishRemindRecall(t *testing.T) {
	var advance func(time.Duration)
	s, srv := newTestServer(t, func(s *Server) { noticeClock(s, &advance) })
	wang := noticeToken(t, srv, "IT0021")
	zl := login(t, srv, "IT0012", protocol.PlatformWindows)
	zhang := authed(t, srv, zl)
	li := connect(t, srv, "IT0002", protocol.PlatformWeb)

	// 附件由文件模块上传，这里直接登记一个王强上传的公告附件。
	s.mu.Lock()
	att := s.addFile(0, "巡检表.xlsx", protocol.FilePurposeNotice, protocol.SenderUser, 9, 0, 0, []byte("stub"), s.now()).info
	s.mu.Unlock()

	req := protocol.NoticeCreateRequest{
		Title:     "机房巡检安排",
		BodyHTML:  `<p onclick="x()">请<b>按时</b>巡检<script>alert(1)</script><img src=x></p><a href="javascript:alert(1)">坏链接</a><a href="https://example.com/a">说明</a>`,
		Important: true, Scope: protocol.NoticeScope{Kind: protocol.NoticeScopeUsers, UserIDs: []int64{17, 21}},
		AttachmentFileIDs: []int64{att.ID}, RequestID: "0193f2d0-4c1a-7e55-8a10-6b2f3c4d5e6f",
	}
	d := noticeOK[protocol.NoticeDetail](t, call(t, srv, http.MethodPost, "/api/v1/notices", wang, "", req), http.StatusCreated)
	wantBody := `<p>请<b>按时</b>巡检</p>坏链接<a href="https://example.com/a" rel="noopener noreferrer" target="_blank">说明</a>`
	if d.BodyHTML != wantBody || d.Summary != "请按时巡检坏链接说明" || d.RecipientCount != 2 || d.PublishDept.ID != 3 || !d.PublishedByMe ||
		d.IsRecipient || d.Scope == nil || fmt.Sprint(d.Scope.Users) != "[{17 张伟} {21 李娜}]" || len(d.Attachments) != 1 || d.Attachments[0].File.Name != "巡检表.xlsx" {
		t.Fatalf("publish = %+v", d)
	}

	// 接收人先收到 notice_new，再收到“公告助手”的卡片。
	var zhangConv int64
	for _, c := range []*client{zhang, li} {
		f := c.read()
		if ev := decode[protocol.NoticeNewEvent](t, f.D); f.T != protocol.FrameEventPush || ev.Kind != protocol.EventNoticeNew ||
			ev.Notice.ID != d.ID || !ev.Notice.Important || ev.Notice.ReadAt != nil {
			t.Fatalf("notice_new = %+v", f)
		}
		f = c.read()
		m := decode[protocol.Message](t, f.D)
		card := decode[protocol.CardContent](t, m.Content)
		if f.T != protocol.FrameMsgPush || m.SenderKind != protocol.SenderApp || m.SenderID != noticeAppID || m.Kind != protocol.MsgKindCard ||
			card.Title != "机房巡检安排" || card.Status == nil || card.Status.Text != "重要公告" || len(card.Fields) != 3 ||
			card.Fields[2].Value != d.Summary || len(card.Buttons) != 1 || card.Buttons[0].URL != fmt.Sprintf("%s/notices/%d", srv.URL, d.ID) {
			t.Fatalf("card = %+v, %s", m, m.Content)
		}
		if c == zhang {
			zhangConv = m.ConvID
		}
	}
	found := false
	for _, v := range ok[protocol.SyncConvsResponse](t, zhang.request(protocol.FrameSyncConvs, struct{}{})).Items {
		found = found || (v.ID == zhangConv && v.Type == protocol.ConvTypeApp && v.Unread == 1)
	}
	if !found {
		t.Fatal("张伟的会话列表里没有公告助手的应用会话")
	}

	// 同一 request_id 重复提交返回第一次的公告，不再推送。
	if again := noticeOK[protocol.NoticeDetail](t, call(t, srv, http.MethodPost, "/api/v1/notices", wang, "", req), http.StatusCreated); again.ID != d.ID {
		t.Fatalf("resubmit created %d, want %d", again.ID, d.ID)
	}
	zhang.write(`{"t":"ping"}`)
	if f := zhang.read(); f.T != protocol.FramePong {
		t.Fatalf("resubmit pushed again: %+v", f)
	}

	s.mu.Lock()
	if bound, ok := s.noticeFileAccess(17, att.ID); !bound || !ok {
		t.Errorf("接收人应能访问附件：%v %v", bound, ok)
	}
	if bound, ok := s.noticeFileAccess(12, att.ID); !bound || ok {
		t.Errorf("范围外的人不能访问附件：%v %v", bound, ok)
	}
	if bound, _ := s.noticeFileAccess(9, 5203); bound {
		t.Error("聊天文件不是公告附件")
	}
	s.mu.Unlock()

	path := fmt.Sprintf("/api/v1/notices/%d", d.ID)
	noticeOK[protocol.NoticeReadResponse](t, call(t, srv, http.MethodPost, path+"/read", zl.AccessToken, "", nil), http.StatusOK)
	st := noticeOK[protocol.NoticeStats](t, call(t, srv, http.MethodGet, path+"/stats", wang, "", nil), http.StatusOK)
	if st.ReadCount != 1 || st.UnreadCount != 1 || fmt.Sprint(st.UnreadByDept) != "[{{3 信息技术部} 1 [{21 李娜}]}]" {
		t.Fatalf("stats = %+v", st)
	}

	// 一键提醒只发给未读的李娜；1 小时内再提醒返回 rate_limited。
	rm := noticeOK[protocol.NoticeRemindResponse](t, call(t, srv, http.MethodPost, path+"/remind", wang, "", nil), http.StatusOK)
	if rm.RemindedCount != 1 || rm.RemindedAt.IsZero() {
		t.Fatalf("remind = %+v", rm)
	}
	f := li.read()
	if m := decode[protocol.Message](t, f.D); f.T != protocol.FrameMsgPush || !strings.Contains(string(m.Content), `"text":"提醒","tone":"warn"`) {
		t.Fatalf("remind card = %+v", f)
	}
	e := apiErr(t, call(t, srv, http.MethodPost, path+"/remind", wang, "", nil), http.StatusTooManyRequests, protocol.CodeRateLimited)
	if e.Details["last_reminded_at"] == nil {
		t.Fatalf("details = %v", e.Details)
	}
	advance(61 * time.Minute)
	if rm := noticeOK[protocol.NoticeRemindResponse](t, call(t, srv, http.MethodPost, path+"/remind", wang, "", nil), http.StatusOK); rm.RemindedCount != 1 {
		t.Fatalf("remind after an hour = %+v", rm)
	}
	li.read() // 第二张提醒卡片
	if st := noticeOK[protocol.NoticeStats](t, call(t, srv, http.MethodGet, path+"/stats", wang, "", nil), http.StatusOK); st.LastRemindedAt == nil {
		t.Fatalf("stats = %+v", st)
	}
	apiErr(t, call(t, srv, http.MethodPost, path+"/remind", zl.AccessToken, "", nil), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, call(t, srv, http.MethodPost, path+"/recall", zl.AccessToken, "", nil), http.StatusNotFound, protocol.CodeNotFound)

	// 撤回：卡片一并撤回（会话里追加撤回事件），接收人收到 notice_recalled。
	rc := noticeOK[protocol.NoticeDetail](t, call(t, srv, http.MethodPost, path+"/recall", wang, "", nil), http.StatusOK)
	if rc.RecalledAt == nil {
		t.Fatalf("recall = %+v", rc)
	}
	f = zhang.read()
	sys := decode[protocol.Message](t, f.D)
	sc := decode[protocol.SystemContent](t, sys.Content)
	if f.T != protocol.FrameMsgPush || sys.Kind != protocol.MsgKindSystem || sc.Event != protocol.SysEventRecall ||
		sc.ActorKind != protocol.SenderApp || sc.ActorID != noticeAppID || sc.MsgSenderKind != protocol.SenderApp {
		t.Fatalf("recall event = %+v", f)
	}
	f = zhang.read()
	if ev := decode[protocol.NoticeRecalledEvent](t, f.D); f.T != protocol.FrameEventPush || ev.Kind != protocol.EventNoticeRecalled || ev.NoticeID != d.ID {
		t.Fatalf("notice_recalled = %+v", f)
	}
	msgs := ok[protocol.SyncMsgsResponse](t, zhang.request(protocol.FrameSyncMsgs, protocol.SyncMsgsRequest{ConvID: zhangConv})).Items
	if len(msgs) != 2 || msgs[0].Recalled == nil || msgs[0].Recalled.ByKind != protocol.SenderApp || msgs[0].Content != nil || msgs[1].Kind != protocol.MsgKindSystem {
		t.Fatalf("app conv after recall = %+v", msgs)
	}
	apiErr(t, call(t, srv, http.MethodGet, path, zl.AccessToken, "", nil), http.StatusGone, protocol.CodeNoticeRecalled)
	apiErr(t, call(t, srv, http.MethodPost, path+"/recall", wang, "", nil), http.StatusGone, protocol.CodeNoticeRecalled)
	apiErr(t, call(t, srv, http.MethodPost, path+"/remind", wang, "", nil), http.StatusGone, protocol.CodeNoticeRecalled)
	if l := noticeOK[protocol.NoticeListResponse](t, call(t, srv, http.MethodGet, "/api/v1/notices", zl.AccessToken, "", nil), http.StatusOK); strings.Contains(noticeIDs(l.Items), fmt.Sprint(d.ID)) {
		t.Fatalf("撤回后接收人列表里还有：%+v", l)
	}
	p := noticeOK[protocol.NoticePublishedResponse](t, call(t, srv, http.MethodGet, "/api/v1/notices/published", wang, "", nil), http.StatusOK)
	if len(p.Items) == 0 || p.Items[0].ID != d.ID || p.Items[0].RecalledAt == nil || p.Items[0].ReadCount != 1 {
		t.Fatalf("我发布的 = %+v", p)
	}
	s.mu.Lock()
	if _, ok := s.noticeFileAccess(17, att.ID); ok {
		t.Error("撤回后接收人不能再访问附件")
	}
	if _, ok := s.noticeFileAccess(9, att.ID); !ok {
		t.Error("撤回后发布人仍能访问附件")
	}
	s.mu.Unlock()
}

func TestNoticePublishErrors(t *testing.T) {
	_, srv := newTestServer(t)
	wang, li, zhang := noticeToken(t, srv, "IT0021"), noticeToken(t, srv, "IT0002"), noticeToken(t, srv, "IT0012")
	pub := func(token string, edit func(*protocol.NoticeCreateRequest)) result {
		req := protocol.NoticeCreateRequest{Title: "测试公告", BodyHTML: "<p>正文</p>", Scope: protocol.NoticeScope{Kind: protocol.NoticeScopeUsers, UserIDs: []int64{9}}}
		if edit != nil {
			edit(&req)
		}
		return call(t, srv, http.MethodPost, "/api/v1/notices", token, "", req)
	}
	apiErr(t, pub(zhang, nil), http.StatusForbidden, protocol.CodeForbidden)
	for _, tc := range []struct {
		name  string
		edit  func(*protocol.NoticeCreateRequest)
		field string
	}{
		{"标题为空", func(r *protocol.NoticeCreateRequest) { r.Title = "  " }, "map[title:required]"},
		{"标题超过 60 字", func(r *protocol.NoticeCreateRequest) { r.Title = strings.Repeat("字", 61) }, "map[title:too_long]"},
		{"净化后没有文字", func(r *protocol.NoticeCreateRequest) { r.BodyHTML = "<script>x()</script><img src=x>" }, "map[body_html:required]"},
		{"没有范围", func(r *protocol.NoticeCreateRequest) { r.Scope = protocol.NoticeScope{} }, "map[scope.kind:required]"},
		{"附件超过 10 个", func(r *protocol.NoticeCreateRequest) {
			r.AttachmentFileIDs = []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}
		}, "map[attachment_file_ids:too_many]"},
		{"request_id 不是 UUID", func(r *protocol.NoticeCreateRequest) { r.RequestID = "abc" }, "map[request_id:invalid]"},
		{"别人上传的附件", func(r *protocol.NoticeCreateRequest) { r.AttachmentFileIDs = []int64{5121} }, "map[attachment_file_ids:not_allowed]"},
		{"聊天文件", func(r *protocol.NoticeCreateRequest) { r.AttachmentFileIDs = []int64{5200} }, "map[attachment_file_ids:not_allowed]"},
		{"接收人都已停用", func(r *protocol.NoticeCreateRequest) { r.Scope.UserIDs = []int64{35} }, "map[scope:no_recipients]"},
	} {
		e := apiErr(t, pub(wang, tc.edit), http.StatusBadRequest, protocol.CodeInvalidRequest)
		if got := fmt.Sprint(e.Details["fields"]); got != tc.field {
			t.Errorf("%s: fields = %s, want %s", tc.name, got, tc.field)
		}
	}
	apiErr(t, pub(wang, func(r *protocol.NoticeCreateRequest) { r.AttachmentFileIDs = []int64{999999} }), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, pub(wang, func(r *protocol.NoticeCreateRequest) { r.DraftID = 999999 }), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, pub(wang, func(r *protocol.NoticeCreateRequest) { r.PublishDeptID = 999 }), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, pub(li, func(r *protocol.NoticeCreateRequest) { r.DraftID = 15 }), http.StatusNotFound, protocol.CodeNotFound) // 别人的草稿
	apiErr(t, pub(li, func(r *protocol.NoticeCreateRequest) { r.Scope = protocol.NoticeScope{Kind: protocol.NoticeScopeAll} }),
		http.StatusForbidden, protocol.CodeNoticeScopeNotAllowed)
	e := apiErr(t, pub(li, func(r *protocol.NoticeCreateRequest) { r.Scope.UserIDs = []int64{17}; r.PublishDeptID = 4 }),
		http.StatusForbidden, protocol.CodeNoticeScopeNotAllowed)
	if fmt.Sprint(e.Details) != "map[dept_ids:[4]]" {
		t.Fatalf("details = %v", e.Details)
	}

	// 每人每分钟最多发布 5 条。
	for i := 0; i < noticePublishPerMin; i++ {
		noticeOK[protocol.NoticeDetail](t, pub(wang, nil), http.StatusCreated)
	}
	apiErr(t, pub(wang, nil), http.StatusTooManyRequests, protocol.CodeRateLimited)
	noticeOK[protocol.NoticeDetail](t, pub(li, func(r *protocol.NoticeCreateRequest) { r.Scope.UserIDs = []int64{21} }), http.StatusCreated)
}

func TestNoticeDrafts(t *testing.T) {
	_, srv := newTestServer(t)
	wang, li, zhang := noticeToken(t, srv, "IT0021"), noticeToken(t, srv, "IT0002"), noticeToken(t, srv, "IT0012")
	const base = "/api/v1/notices/drafts"
	drafts := func(token string) protocol.NoticeDraftListResponse {
		t.Helper()
		return noticeOK[protocol.NoticeDraftListResponse](t, call(t, srv, http.MethodGet, base, token, "", nil), http.StatusOK)
	}

	l := drafts(wang)
	if len(l.Items) != 1 || l.Items[0].ID != 15 || l.Items[0].ScopeKind != protocol.NoticeScopeAll || !l.Items[0].Important ||
		!strings.HasPrefix(l.Items[0].Summary, "各部门、各位同事：春节假期") {
		t.Fatalf("drafts = %+v", l)
	}
	if l := drafts(li); len(l.Items) != 0 {
		t.Fatalf("李娜没有草稿：%+v", l)
	}
	apiErr(t, call(t, srv, http.MethodGet, base, zhang, "", nil), http.StatusForbidden, protocol.CodeForbidden)

	r := call(t, srv, http.MethodPost, base, wang, "", protocol.NoticeDraftSaveRequest{Title: "草稿二"})
	d := noticeOK[protocol.NoticeDraft](t, r, http.StatusCreated)
	if d.Title != "草稿二" || d.Scope != nil || d.PublishDept != nil || !strings.Contains(string(r.body), `"attachments":[]`) {
		t.Fatalf("create = %s", r.body)
	}
	path := fmt.Sprintf("%s/%d", base, d.ID)
	save := protocol.NoticeDraftSaveRequest{Title: "草稿二改", BodyHTML: "<p>内容<script>x</script></p>",
		Scope: &protocol.NoticeScope{Kind: protocol.NoticeScopeDepts, DeptIDs: []int64{32}}, PublishDeptID: 3}
	d = noticeOK[protocol.NoticeDraft](t, call(t, srv, http.MethodPut, path, wang, "", save), http.StatusOK)
	if d.Title != "草稿二改" || d.BodyHTML != "<p>内容</p>" || d.Scope == nil || fmt.Sprint(d.Scope.Depts) != "[{32 运维组}]" ||
		d.PublishDept == nil || d.PublishDept.ID != 3 {
		t.Fatalf("save = %+v", d)
	}
	if got := noticeOK[protocol.NoticeDraft](t, call(t, srv, http.MethodGet, path, wang, "", nil), http.StatusOK); got.Title != "草稿二改" {
		t.Fatalf("get = %+v", got)
	}
	if l := drafts(wang); len(l.Items) != 2 || l.Items[0].ID != d.ID {
		t.Fatalf("按最后保存时间倒序：%+v", l)
	}

	// 只有起草人能看到和改；删除别人的草稿也返回 204，但不生效。
	apiErr(t, call(t, srv, http.MethodGet, base+"/15", li, "", nil), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, call(t, srv, http.MethodPut, base+"/15", li, "", save), http.StatusNotFound, protocol.CodeNotFound)
	if r := call(t, srv, http.MethodDelete, base+"/15", li, "", nil); r.status != http.StatusNoContent {
		t.Fatalf("delete = %d", r.status)
	}
	noticeOK[protocol.NoticeDraft](t, call(t, srv, http.MethodGet, base+"/15", wang, "", nil), http.StatusOK)
	apiErr(t, call(t, srv, http.MethodPost, base, wang, "", protocol.NoticeDraftSaveRequest{Title: strings.Repeat("字", 61)}),
		http.StatusBadRequest, protocol.CodeInvalidRequest)
	apiErr(t, call(t, srv, http.MethodPost, base, li, "", protocol.NoticeDraftSaveRequest{Scope: &protocol.NoticeScope{Kind: protocol.NoticeScopeAll}}),
		http.StatusForbidden, protocol.CodeNoticeScopeNotAllowed)
	apiErr(t, call(t, srv, http.MethodDelete, base+"/15", zhang, "", nil), http.StatusForbidden, protocol.CodeForbidden)

	// 从草稿发布后草稿删除；再用同一草稿发布返回 not_found。
	pub := protocol.NoticeCreateRequest{Title: "草稿二改", BodyHTML: "<p>内容</p>", Scope: *save.Scope, DraftID: d.ID}
	noticeOK[protocol.NoticeDetail](t, call(t, srv, http.MethodPost, "/api/v1/notices", wang, "", pub), http.StatusCreated)
	apiErr(t, call(t, srv, http.MethodGet, path, wang, "", nil), http.StatusNotFound, protocol.CodeNotFound)
	apiErr(t, call(t, srv, http.MethodPost, "/api/v1/notices", wang, "", pub), http.StatusNotFound, protocol.CodeNotFound)
	if r := call(t, srv, http.MethodDelete, base+"/15", wang, "", nil); r.status != http.StatusNoContent {
		t.Fatalf("delete = %d", r.status)
	}
	if l := drafts(wang); len(l.Items) != 0 {
		t.Fatalf("drafts after delete = %+v", l)
	}

	// 每人最多 20 份草稿。
	for i := 0; i < noticeDraftMax; i++ {
		noticeOK[protocol.NoticeDraft](t, call(t, srv, http.MethodPost, base, wang, "", nil), http.StatusCreated)
	}
	e := apiErr(t, call(t, srv, http.MethodPost, base, wang, "", nil), http.StatusConflict, protocol.CodeConflict)
	if e.Details["limit"] != float64(noticeDraftMax) {
		t.Fatalf("details = %v", e.Details)
	}
}
