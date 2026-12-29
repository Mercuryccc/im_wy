package stub

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

const (
	openInspectID     = "app7c2e91d4b03a"
	openInspectSecret = "sk_stub-inspect-secret" //nolint:gosec // 接口桩的示例凭证
)

func openPostToken(t *testing.T, srv *httptest.Server, appID, secret string) appResult {
	t.Helper()
	return appDo(t, srv, appReq{method: http.MethodPost, path: "/open/v1/auth/token",
		body: protocol.OpenTokenRequest{AppID: appID, AppSecret: secret}})
}

// openGetToken 换一个应用访问令牌。
func openGetToken(t *testing.T, srv *httptest.Server, appID, secret string) string {
	t.Helper()
	tok := appWant[protocol.OpenTokenResponse](t, openPostToken(t, srv, appID, secret), http.StatusOK)
	if !strings.HasPrefix(tok.AccessToken, "oat_") || tok.TokenType != "Bearer" || tok.ExpiresIn != 7200 {
		t.Fatalf("token = %+v", tok)
	}
	return tok.AccessToken
}

// openWantErr 检查开放接口的失败格式 {code, msg, request_id}，request_id 与响应头 X-Request-Id 一致。
func openWantErr(t *testing.T, r appResult, status int, code string) protocol.OpenError {
	t.Helper()
	e := decode[protocol.OpenError](t, r.body)
	if r.status != status || e.Code != code || e.Msg == "" || e.RequestID == "" || e.RequestID != r.header.Get("X-Request-Id") {
		t.Fatalf("got %d %s (X-Request-Id %q), want %d %s", r.status, r.body, r.header.Get("X-Request-Id"), status, code)
	}
	return e
}

func openSendReq(reqID, toType string, toID int64, kind string, content any) protocol.OpenSendRequest {
	return protocol.OpenSendRequest{RequestID: reqID, To: protocol.OpenReceiver{Type: toType, ID: toID}, Kind: kind,
		Content: mustJSON(content)}
}

func openSend(t *testing.T, srv *httptest.Server, token string, req protocol.OpenSendRequest) appResult {
	t.Helper()
	return appDo(t, srv, appReq{method: http.MethodPost, path: "/open/v1/messages", token: token, body: req})
}

// openNextPush 读下一帧，要求是 typ 类型的推送。
func openNextPush(t *testing.T, c *client, typ string) json.RawMessage {
	t.Helper()
	f := c.read()
	if f.T != typ {
		t.Fatalf("want %s, got %+v", typ, f)
	}
	return f.D
}

func TestOpenTokenAndAuth(t *testing.T) {
	_, srv, clk := appTestServer(t)

	r := openPostToken(t, srv, openInspectID, "wrong")
	openWantErr(t, r, http.StatusUnauthorized, protocol.CodeOpenInvalidCredentials)
	openWantErr(t, openPostToken(t, srv, "", ""), http.StatusBadRequest, protocol.CodeInvalidRequest)
	openWantErr(t, openPostToken(t, srv, "old-attendance", "sk_stub-disabled-secret"), http.StatusForbidden, protocol.CodeOpenAppDisabled)
	openWantErr(t, openPostToken(t, srv, "sso-test", "sk_stub-sso-test-secret"), http.StatusForbidden, protocol.CodeOpenScopeRequired)

	// 缺权限、没带令牌。
	contacts := openGetToken(t, srv, "contacts-sync", "sk_stub-contacts-secret")
	e := openWantErr(t, openSend(t, srv, contacts, openSendReq("r1", protocol.OpenReceiverUser, 17, protocol.MsgKindText,
		protocol.TextContent{Text: "hi"})), http.StatusForbidden, protocol.CodeOpenScopeRequired)
	if !strings.Contains(e.Msg, protocol.OpenScopeMsgSend) {
		t.Fatalf("msg = %q", e.Msg)
	}
	openWantErr(t, appDo(t, srv, appReq{method: http.MethodGet, path: "/open/v1/contacts/departments"}),
		http.StatusUnauthorized, protocol.CodeUnauthorized)

	// 换新令牌后旧令牌还能用 5 分钟。
	old := openGetToken(t, srv, openInspectID, openInspectSecret)
	fresh := openGetToken(t, srv, openInspectID, openInspectSecret)
	send := func(tok, id string) appResult {
		return openSend(t, srv, tok, openSendReq(id, protocol.OpenReceiverGroup, 1101, protocol.MsgKindText, protocol.TextContent{Text: id}))
	}
	appWant[protocol.OpenSendResponse](t, send(old, "a1"), http.StatusCreated)
	clk.add(6 * time.Minute)
	openWantErr(t, send(old, "a2"), http.StatusUnauthorized, protocol.CodeUnauthorized)
	appWant[protocol.OpenSendResponse](t, send(fresh, "a3"), http.StatusCreated)
	clk.add(2 * time.Hour)
	openWantErr(t, send(fresh, "a4"), http.StatusUnauthorized, protocol.CodeUnauthorized)

	// IP 白名单：网段写成 IPv4 映射的 IPv6 也认；只允许别的地址时本机来的请求被拒绝。
	admin := appLogin(t, srv, "IT0021")
	mapped := []string{"::ffff:127.0.0.0/104"}
	if app := appWant[protocol.OpenApp](t, appDo(t, srv, appReq{method: http.MethodPatch, path: "/api/v1/admin/apps/7", token: admin,
		body: protocol.OpenAppUpdateRequest{IPAllowlist: &mapped}}), http.StatusOK); app.IPAllowlist[0] != "127.0.0.0/8" {
		t.Fatalf("白名单 = %v", app.IPAllowlist)
	}
	openGetToken(t, srv, openInspectID, openInspectSecret)
	ips := []string{"10.1.1.1"}
	appWant[protocol.OpenApp](t, appDo(t, srv, appReq{method: http.MethodPatch, path: "/api/v1/admin/apps/7", token: admin,
		body: protocol.OpenAppUpdateRequest{IPAllowlist: &ips}}), http.StatusOK)
	openWantErr(t, openPostToken(t, srv, openInspectID, openInspectSecret), http.StatusForbidden, protocol.CodeIPNotAllowed)

	// 调用记录里有这些调用。
	calls := appWant[protocol.OpenCallsResponse](t, appDo(t, srv, appReq{method: http.MethodGet,
		path: "/api/v1/admin/apps/calls?app_id=7", token: admin}), http.StatusOK)
	if calls.Items[0].Event != protocol.OpenCallEventToken || calls.Items[0].Result != protocol.OpenCallResultRejected ||
		calls.Items[0].ErrorCode != protocol.CodeIPNotAllowed {
		t.Fatalf("calls = %+v", calls.Items[0])
	}
}

func TestOpenSendRecallCard(t *testing.T) {
	s, srv, clk := appTestServer(t)
	tok := openGetToken(t, srv, openInspectID, openInspectSecret)
	wq := connect(t, srv, "IT0021", protocol.PlatformWindows)

	// 发到群：成员收到 msg.push，发送者是应用。
	text := openSendReq("job-1", protocol.OpenReceiverGroup, 1101, protocol.MsgKindText, protocol.TextContent{Text: "巡检完成"})
	sent := appWant[protocol.OpenSendResponse](t, openSend(t, srv, tok, text), http.StatusCreated)
	push := decode[protocol.Message](t, openNextPush(t, wq, protocol.FrameMsgPush))
	if push.ID != sent.MessageID || push.SenderKind != protocol.SenderApp || push.SenderID != 7 || sent.ConvID != 1101 || sent.Seq != 13 {
		t.Fatalf("sent = %+v push = %+v", sent, push)
	}
	// 幂等：同一个 request_id 返回第一次的结果。
	dup := appWant[protocol.OpenSendResponse](t, openSend(t, srv, tok, text), http.StatusOK)
	if !dup.Duplicate || dup.MessageID != sent.MessageID {
		t.Fatalf("dup = %+v", dup)
	}

	// 发给个人：建应用会话；不在可见范围、群不在列表里都是 receiver_not_allowed。
	toUser := appWant[protocol.OpenSendResponse](t, openSend(t, srv, tok, openSendReq("job-2", protocol.OpenReceiverUser, 17,
		protocol.MsgKindMarkdown, protocol.MarkdownContent{Title: "日报", Text: "**正常**"})), http.StatusCreated)
	s.mu.Lock()
	appConv := s.convs[toUser.ConvID]
	s.mu.Unlock()
	if appConv == nil || appConv.typ != protocol.ConvTypeApp || appConv.members[17] == nil || len(appConv.members) != 1 {
		t.Fatalf("app conv = %+v", appConv)
	}
	again := appWant[protocol.OpenSendResponse](t, openSend(t, srv, tok, openSendReq("job-3", protocol.OpenReceiverUser, 17,
		protocol.MsgKindText, protocol.TextContent{Text: "再来一条"})), http.StatusCreated)
	if again.ConvID != toUser.ConvID || again.Seq != 2 {
		t.Fatalf("again = %+v", again)
	}
	openWantErr(t, openSend(t, srv, tok, openSendReq("job-4", protocol.OpenReceiverUser, 41, protocol.MsgKindText,
		protocol.TextContent{Text: "x"})), http.StatusForbidden, protocol.CodeOpenReceiverNotAllowed)
	openWantErr(t, openSend(t, srv, tok, openSendReq("job-5", protocol.OpenReceiverUser, 35, protocol.MsgKindText,
		protocol.TextContent{Text: "x"})), http.StatusForbidden, protocol.CodeOpenReceiverNotAllowed)
	openWantErr(t, openSend(t, srv, tok, openSendReq("job-6", protocol.OpenReceiverGroup, 1024, protocol.MsgKindText,
		protocol.TextContent{Text: "x"})), http.StatusForbidden, protocol.CodeOpenReceiverNotAllowed)

	// 内容校验。
	for _, bad := range []protocol.OpenSendRequest{
		openSendReq("bad id", protocol.OpenReceiverGroup, 1101, protocol.MsgKindText, protocol.TextContent{Text: "x"}),
		openSendReq("v1", protocol.OpenReceiverGroup, 1101, protocol.MsgKindText, protocol.TextContent{Text: "x", MentionAll: true}),
		openSendReq("v2", protocol.OpenReceiverGroup, 1101, protocol.MsgKindText, protocol.TextContent{Text: strings.Repeat("字", 5001)}),
		openSendReq("v3", protocol.OpenReceiverGroup, 1101, protocol.MsgKindLink, protocol.LinkContent{Title: "x", URL: "ftp://a"}),
		openSendReq("v4", protocol.OpenReceiverGroup, 1101, protocol.MsgKindCard, protocol.CardContent{Title: "x",
			Status: &protocol.CardStatus{Text: "状态文字太长了超过八个", Tone: protocol.ToneOK}}),
		openSendReq("v5", protocol.OpenReceiverGroup, 1101, protocol.MsgKindSystem, protocol.TextContent{Text: "x"}),
		openSendReq("v6", "dept", 1101, protocol.MsgKindText, protocol.TextContent{Text: "x"}),
	} {
		openWantErr(t, openSend(t, srv, tok, bad), http.StatusBadRequest, protocol.CodeInvalidRequest)
	}
	openWantErr(t, appDo(t, srv, appReq{method: http.MethodPost, path: "/open/v1/messages", token: tok,
		body: bytes.Repeat([]byte(" "), openBodyMax+1)}), http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge)

	// 卡片：更新推 card_updated；撤回后不能再更新。
	card := protocol.CardContent{Title: "机房巡检", Status: &protocol.CardStatus{Text: "进行中", Tone: protocol.ToneInfo},
		Fields: []protocol.CardField{{Label: "机房", Value: "三楼"}}, Buttons: []protocol.CardButton{{Text: "查看", URL: "https://ops.unit.local/1"}}}
	cs := appWant[protocol.OpenSendResponse](t, openSend(t, srv, tok, openSendReq("card-1", protocol.OpenReceiverGroup, 1101,
		protocol.MsgKindCard, card)), http.StatusCreated)
	openNextPush(t, wq, protocol.FrameMsgPush)
	card.Status = &protocol.CardStatus{Text: "已完成", Tone: protocol.ToneOK}
	clk.add(10 * time.Minute) // 更新卡片不受撤回时限限制
	upd := appWant[protocol.OpenCardUpdateResponse](t, appDo(t, srv, appReq{method: http.MethodPut, path: "/open/v1/cards/" + cs.MessageID,
		token: tok, body: protocol.OpenCardUpdateRequest{Card: card}}), http.StatusOK)
	ev := decode[protocol.OpenCardUpdatedEvent](t, openNextPush(t, wq, protocol.FrameEventPush))
	if upd.MessageID != cs.MessageID || ev.Kind != protocol.EventCardUpdated || ev.MsgID != cs.MessageID || ev.Seq != cs.Seq ||
		ev.Content.Status.Text != "已完成" {
		t.Fatalf("update = %+v event = %+v", upd, ev)
	}
	openWantErr(t, appDo(t, srv, appReq{method: http.MethodPut, path: "/open/v1/cards/" + sent.MessageID, token: tok,
		body: protocol.OpenCardUpdateRequest{Card: card}}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	openWantErr(t, appDo(t, srv, appReq{method: http.MethodPut, path: "/open/v1/cards/" + cs.MessageID, token: tok,
		body: protocol.OpenCardUpdateRequest{Card: protocol.CardContent{}}}), http.StatusBadRequest, protocol.CodeInvalidRequest)

	// 撤回：超过 2 分钟不行；时限内可以，推系统消息；重复撤回返回原结果。
	recall := func(id string) appResult {
		return appDo(t, srv, appReq{method: http.MethodPost, path: "/open/v1/messages/" + id + "/recall", token: tok})
	}
	openWantErr(t, recall(cs.MessageID), http.StatusForbidden, protocol.CodeRecallExpired)
	fresh := appWant[protocol.OpenSendResponse](t, openSend(t, srv, tok, openSendReq("card-2", protocol.OpenReceiverGroup, 1101,
		protocol.MsgKindCard, card)), http.StatusCreated)
	openNextPush(t, wq, protocol.FrameMsgPush)
	clk.add(time.Minute)
	rc := appWant[protocol.OpenRecallResponse](t, recall(fresh.MessageID), http.StatusOK)
	sys := decode[protocol.Message](t, openNextPush(t, wq, protocol.FrameMsgPush))
	var sc protocol.SystemContent
	_ = json.Unmarshal(sys.Content, &sc)
	if rc.MessageID != fresh.MessageID || sys.SenderKind != protocol.SenderSystem || sc.Event != protocol.SysEventRecall ||
		sc.ActorKind != protocol.SenderApp || sc.MsgID != fresh.MessageID || sc.MsgSenderKind != protocol.SenderApp {
		t.Fatalf("recall = %+v sys = %+v %+v", rc, sys, sc)
	}
	appWant[protocol.OpenRecallResponse](t, recall(fresh.MessageID), http.StatusOK)
	s.mu.Lock()
	ref := s.msgByID[fresh.MessageID]
	m := s.convs[ref.convID].msgs[ref.seq-1]
	s.mu.Unlock()
	if m.Recalled == nil || m.Recalled.ByKind != protocol.SenderApp || m.Content != nil {
		t.Fatalf("recalled msg = %+v", m)
	}
	openWantErr(t, appDo(t, srv, appReq{method: http.MethodPut, path: "/open/v1/cards/" + fresh.MessageID, token: tok,
		body: protocol.OpenCardUpdateRequest{Card: card}}), http.StatusConflict, protocol.CodeOpenMessageRecalled)
	// 不是本应用发的消息。
	openWantErr(t, recall("0193f2c4-7a1e-7c3b-9f00-2b6c1d4e5f60"), http.StatusNotFound, protocol.CodeNotFound)
}

func TestOpenReceiverRateLimit(t *testing.T) {
	_, srv, clk := appTestServer(t)
	tok := openGetToken(t, srv, openInspectID, openInspectSecret)
	for i := range openReceiverRate {
		appWant[protocol.OpenSendResponse](t, openSend(t, srv, tok, openSendReq(fmt.Sprintf("n-%d", i), protocol.OpenReceiverUser, 17,
			protocol.MsgKindText, protocol.TextContent{Text: "x"})), http.StatusCreated)
	}
	r := openSend(t, srv, tok, openSendReq("n-x", protocol.OpenReceiverUser, 17, protocol.MsgKindText, protocol.TextContent{Text: "x"}))
	openWantErr(t, r, http.StatusTooManyRequests, protocol.CodeOpenReceiverRateLimited)
	if r.header.Get("Retry-After") == "" {
		t.Fatal("missing Retry-After")
	}
	// 别的接收方不受影响；过了 1 分钟恢复。
	appWant[protocol.OpenSendResponse](t, openSend(t, srv, tok, openSendReq("g-1", protocol.OpenReceiverGroup, 1101,
		protocol.MsgKindText, protocol.TextContent{Text: "x"})), http.StatusCreated)
	clk.add(time.Minute)
	appWant[protocol.OpenSendResponse](t, openSend(t, srv, tok, openSendReq("n-y", protocol.OpenReceiverUser, 17,
		protocol.MsgKindText, protocol.TextContent{Text: "x"})), http.StatusCreated)

	// 每秒 50 次：时钟不动时第 51 次被拒绝。
	var last appResult
	for i := 0; i < openAppRate+1; i++ {
		last = appDo(t, srv, appReq{method: http.MethodPost, path: "/open/v1/messages/none/recall", token: tok})
	}
	openWantErr(t, last, http.StatusTooManyRequests, protocol.CodeRateLimited)
}

func openUpload(t *testing.T, srv *httptest.Server, token, name string, data []byte) appResult {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	if name != "" {
		fw, err := w.CreateFormFile("file", name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = fw.Write(data)
	}
	_ = w.Close()
	return appDo(t, srv, appReq{method: http.MethodPost, path: "/open/v1/files", token: token, ctype: w.FormDataContentType(), body: buf.Bytes()})
}

func TestOpenContactsAndFiles(t *testing.T) {
	_, srv, _ := appTestServer(t)
	ct := openGetToken(t, srv, "contacts-sync", "sk_stub-contacts-secret")
	get := func(path string) appResult {
		return appDo(t, srv, appReq{method: http.MethodGet, path: path, token: ct})
	}

	depts := appWant[protocol.OpenDeptsResponse](t, get("/open/v1/contacts/departments"), http.StatusOK)
	if len(depts.Items) != 3 || depts.Items[0].ID != 3 || depts.Items[0].ParentID == nil || *depts.Items[0].ParentID != 1 {
		t.Fatalf("depts = %+v", depts)
	}
	users := appWant[protocol.OpenContactUsersResponse](t, get("/open/v1/contacts/users"), http.StatusOK)
	ids := map[int64]protocol.OpenContactUser{}
	for _, u := range users.Items {
		ids[u.UserID] = u
	}
	if len(ids) != 7 || ids[35].UserID != 0 || ids[51].UserID != 0 || ids[41].Name != "周敏" || len(ids[41].Depts) != 0 ||
		len(ids[21].Depts) != 1 || ids[21].EmployeeNo != "IT0002" {
		t.Fatalf("users = %+v", users.Items)
	}
	sub := appWant[protocol.OpenContactUsersResponse](t, get("/open/v1/contacts/users?dept_id=32"), http.StatusOK)
	if len(sub.Items) != 1 || sub.Items[0].UserID != 17 || !sub.Items[0].Depts[0].IsPrimary {
		t.Fatalf("dept 32 = %+v", sub)
	}
	rec := appWant[protocol.OpenContactUsersResponse](t, get("/open/v1/contacts/users?dept_id=3&recursive=true&limit=2"), http.StatusOK)
	if len(rec.Items) != 2 || rec.NextCursor == "" {
		t.Fatalf("recursive = %+v", rec)
	}
	openWantErr(t, get("/open/v1/contacts/users?dept_id=4"), http.StatusNotFound, protocol.CodeNotFound)
	openWantErr(t, get("/open/v1/contacts/users?limit=0"), http.StatusBadRequest, protocol.CodeInvalidRequest)
	one := appWant[protocol.OpenContactUser](t, get("/open/v1/contacts/users/17"), http.StatusOK)
	if one.Name != "张伟" {
		t.Fatalf("user = %+v", one)
	}
	openWantErr(t, get("/open/v1/contacts/users/51"), http.StatusNotFound, protocol.CodeNotFound)

	resolve := func(idType string, values []string) appResult {
		return appDo(t, srv, appReq{method: http.MethodPost, path: "/open/v1/contacts/users/resolve", token: ct,
			body: protocol.OpenResolveRequest{IDType: idType, Values: values}})
	}
	res := appWant[protocol.OpenResolveResponse](t, resolve(protocol.OpenIDTypeEmployeeNo, []string{"IT0012", "BW0051", "XX"}), http.StatusOK)
	if len(res.Items) != 3 || res.Items[0].UserID == nil || *res.Items[0].UserID != 17 || res.Items[1].UserID != nil || res.Items[2].UserID != nil {
		t.Fatalf("resolve = %s", mustJSON(res))
	}
	res = appWant[protocol.OpenResolveResponse](t, resolve(protocol.OpenIDTypeMobile, []string{"+86 138-0000-0012"}), http.StatusOK)
	if res.Items[0].UserID == nil || *res.Items[0].UserID != 17 {
		t.Fatalf("resolve mobile = %s", mustJSON(res))
	}
	res = appWant[protocol.OpenResolveResponse](t, resolve(protocol.OpenIDTypeEmail, []string{" ZhangWei@corp.local ", ""}), http.StatusOK)
	if res.Items[0].UserID == nil || *res.Items[0].UserID != 17 || res.Items[1].UserID != nil {
		t.Fatalf("resolve email = %s", mustJSON(res))
	}
	openWantErr(t, resolve("name", []string{"x"}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	openWantErr(t, resolve(protocol.OpenIDTypeEmail, nil), http.StatusBadRequest, protocol.CodeInvalidRequest)

	// 上传文件后在消息里引用；引用别人的文件是 not_found。
	openWantErr(t, openUpload(t, srv, ct, "a.txt", []byte("x")), http.StatusForbidden, protocol.CodeOpenScopeRequired)
	tok := openGetToken(t, srv, openInspectID, openInspectSecret)
	openWantErr(t, openUpload(t, srv, tok, "", nil), http.StatusBadRequest, protocol.CodeInvalidRequest)
	openWantErr(t, openUpload(t, srv, tok, "工资表\u202excod.exe", []byte("x")), http.StatusBadRequest, protocol.CodeInvalidRequest)
	up := appWant[protocol.OpenFileUploadResponse](t, openUpload(t, srv, tok, "夜间备份报告.png", appPNG(4, 3)), http.StatusCreated)
	if up.FileID == 0 || up.Name != "夜间备份报告.png" || up.Mime != "image/png" {
		t.Fatalf("upload = %+v", up)
	}
	img := appWant[protocol.OpenSendResponse](t, openSend(t, srv, tok, openSendReq("img-1", protocol.OpenReceiverGroup, 1101,
		protocol.MsgKindImage, protocol.ImageContent{File: protocol.FileRef{ID: up.FileID}})), http.StatusCreated)
	if img.MessageID == "" {
		t.Fatal("no message id")
	}
	// 同一个文件发给个人：复制一份绑定到应用会话。
	appWant[protocol.OpenSendResponse](t, openSend(t, srv, tok, openSendReq("img-2", protocol.OpenReceiverUser, 17,
		protocol.MsgKindFile, protocol.FileContent{File: protocol.FileRef{ID: up.FileID}})), http.StatusCreated)
	openWantErr(t, openSend(t, srv, tok, openSendReq("img-3", protocol.OpenReceiverGroup, 1101, protocol.MsgKindFile,
		protocol.FileContent{File: protocol.FileRef{ID: 999999}})), http.StatusNotFound, protocol.CodeNotFound)
}
