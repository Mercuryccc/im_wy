package stub

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

const (
	hookAlarmKey = "stub-alarm-robot-key-0000000000000000000000" // 机器人 12，企业微信格式，开了签名，在群 1101
	hookBuildKey = "stub-build-robot-key-0000000000000000000000" // 机器人 13，本系统格式，没开签名，在群 1024
)

var hookAlarmSecret = "SEC" + strings.Repeat("a1b2c3d4", 8)

// hookSigned 给 Webhook 地址加上 timestamp 和 sign。
func hookSigned(path, secret string, at time.Time) string {
	ts := strconv.FormatInt(at.UnixMilli(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "\n" + secret))
	return path + "?" + url.Values{"timestamp": {ts}, "sign": {base64.StdEncoding.EncodeToString(mac.Sum(nil))}}.Encode()
}

func hookPost(t *testing.T, srv *httptest.Server, path, body string) appResult {
	t.Helper()
	return appDo(t, srv, appReq{method: http.MethodPost, path: path, body: []byte(body), ctype: "application/json"})
}

// hookWant 检查 Webhook 的响应：errcode 等于 HTTP 状态码，失败时 code 是错误码。
func hookWant(t *testing.T, r appResult, status int, code string) protocol.RobotHookResponse {
	t.Helper()
	v := decode[protocol.RobotHookResponse](t, r.body)
	wantErr := 0
	if status != http.StatusOK {
		wantErr = status
	}
	if r.status != status || v.ErrCode != wantErr || v.Code != code || v.ErrMsg == "" {
		t.Fatalf("got %d %s, want %d %q", r.status, r.body, status, code)
	}
	return v
}

func TestHookPushFormats(t *testing.T) {
	s, srv, clk := appTestServer(t)
	wq := connect(t, srv, "IT0021", protocol.PlatformWindows)
	build := "/hooks/robot/" + hookBuildKey
	alarm := "/hooks/robot/" + hookAlarmKey

	// 本系统格式：@ 按工号找群成员。
	ok := hookWant(t, hookPost(t, srv, build, `{"kind":"text","content":{"text":"构建成功"},"mention_employee_nos":["IT0012","IT0010"]}`),
		http.StatusOK, "")
	push := decode[protocol.Message](t, openNextPush(t, wq, protocol.FrameMsgPush))
	var text protocol.TextContent
	_ = json.Unmarshal(push.Content, &text)
	if push.ID != ok.MessageID || push.SenderKind != protocol.SenderRobot || push.SenderID != 13 || push.ConvID != 1024 ||
		text.Text != "构建成功" || len(text.Mentions) != 1 || text.Mentions[0] != 17 {
		t.Fatalf("push = %+v %+v", push, text)
	}
	hookWant(t, hookPost(t, srv, build, `{"msgtype":"text","text":{"content":"x"}}`), http.StatusBadRequest, protocol.CodeRobotFormatMismatch)
	hookWant(t, hookPost(t, srv, build, `{"kind":"image","content":{"file":{"id":1}}}`), http.StatusBadRequest, protocol.CodeRobotMsgTypeUnsupported)
	hookWant(t, hookPost(t, srv, build, `{"kind":"markdown","content":{"text":"x"},"mention_mobiles":["13800000012"]}`),
		http.StatusBadRequest, protocol.CodeInvalidRequest)
	hookWant(t, hookPost(t, srv, build, `{"kind":"text","content":{"text":""}}`), http.StatusBadRequest, protocol.CodeInvalidRequest)
	hookWant(t, hookPost(t, srv, build, `not json`), http.StatusBadRequest, protocol.CodeInvalidRequest)
	hookWant(t, hookPost(t, srv, build, `{"kind":"card","content":{"title":"发布","buttons":[{"text":"查看","url":"https://ci.unit.local/1"}]}}`),
		http.StatusOK, "")
	openNextPush(t, wq, protocol.FrameMsgPush)

	// 签名：没带、不对、过期都拒绝。
	wecom := `{"msgtype":"text","text":{"content":"磁盘告警","mentioned_mobile_list":["138-0000-0012","@all"]}}`
	hookWant(t, hookPost(t, srv, alarm, wecom), http.StatusUnauthorized, protocol.CodeRobotSignInvalid)
	hookWant(t, hookPost(t, srv, hookSigned(alarm, "SECwrong", clk.now()), wecom), http.StatusUnauthorized, protocol.CodeRobotSignInvalid)
	hookWant(t, hookPost(t, srv, hookSigned(alarm, hookAlarmSecret, clk.now().Add(-6*time.Minute)), wecom),
		http.StatusUnauthorized, protocol.CodeRobotTimestampExpired)
	ok = hookWant(t, hookPost(t, srv, hookSigned(alarm, hookAlarmSecret, clk.now()), wecom), http.StatusOK, "")
	push = decode[protocol.Message](t, openNextPush(t, wq, protocol.FrameMsgPush))
	text = protocol.TextContent{}
	_ = json.Unmarshal(push.Content, &text)
	if push.ID != ok.MessageID || push.ConvID != 1101 || len(text.Mentions) != 1 || text.Mentions[0] != 17 || text.MentionAll {
		t.Fatalf("wecom push = %+v %+v", push, text)
	}
	md := hookWant(t, hookPost(t, srv, hookSigned(alarm, hookAlarmSecret, clk.now()),
		`{"msgtype":"markdown","markdown":{"content":"## 巡检结果\n> 一切正常"}}`), http.StatusOK, "")
	push = decode[protocol.Message](t, openNextPush(t, wq, protocol.FrameMsgPush))
	var mc protocol.MarkdownContent
	_ = json.Unmarshal(push.Content, &mc)
	if push.ID != md.MessageID || push.Kind != protocol.MsgKindMarkdown || mc.Title != "巡检结果" {
		t.Fatalf("markdown push = %+v %+v", push, mc)
	}
	hookWant(t, hookPost(t, srv, hookSigned(alarm, hookAlarmSecret, clk.now()), `{"msgtype":"markdown","markdown":{"title":"a","text":"b"}}`),
		http.StatusBadRequest, protocol.CodeRobotFormatMismatch)
	hookWant(t, hookPost(t, srv, hookSigned(alarm, hookAlarmSecret, clk.now()), `{"msgtype":"news","news":{}}`),
		http.StatusBadRequest, protocol.CodeRobotMsgTypeUnsupported)
	hookWant(t, hookPost(t, srv, hookSigned(alarm, hookAlarmSecret, clk.now()), `{"kind":"text","content":{"text":"x"}}`),
		http.StatusBadRequest, protocol.CodeRobotFormatMismatch)

	// 地址和方法。
	r := appDo(t, srv, appReq{method: http.MethodGet, path: build})
	hookWant(t, r, http.StatusMethodNotAllowed, "")
	if r.header.Get("Allow") != http.MethodPost {
		t.Fatalf("Allow = %q", r.header.Get("Allow"))
	}
	hookWant(t, hookPost(t, srv, "/hooks/robot/unknown", `{}`), http.StatusNotFound, protocol.CodeNotFound)
	hookWant(t, hookPost(t, srv, build, strings.Repeat(" ", hookBodyMax+1)), http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge)

	// 频率：每分钟 20 条。
	clk.add(time.Minute)
	for range hookRate {
		hookWant(t, hookPost(t, srv, build, `{"kind":"text","content":{"text":"x"}}`), http.StatusOK, "")
	}
	r = hookPost(t, srv, build, `{"kind":"text","content":{"text":"x"}}`)
	hookWant(t, r, http.StatusTooManyRequests, protocol.CodeRateLimited)
	if r.header.Get("Retry-After") == "" {
		t.Fatal("missing Retry-After")
	}
	s.mu.Lock()
	today := hookToday(appSt(s).hook.robots[13], s.now())
	s.mu.Unlock()
	if today < hookRate {
		t.Fatalf("today = %d", today)
	}
	hookWant(t, hookPost(t, srv, strings.Replace(hookSigned(alarm, hookAlarmSecret, clk.now()), "?", "&", 1), wecom), http.StatusOK, "") // 直接接在地址后面
}

func TestHookManage(t *testing.T) {
	_, srv, clk := appTestServer(t)
	wq, zw, zm := appLogin(t, srv, "IT0021"), appLogin(t, srv, "IT0012"), appLogin(t, srv, "BG0041")
	robots := "/api/v1/convs/1101/robots"

	// 普通成员只能看，看不到 IP 白名单；不是成员不能看。
	list := appWant[protocol.RobotListResponse](t, appDo(t, srv, appReq{method: http.MethodGet, path: robots, token: zw}), http.StatusOK)
	if list.CanManage || len(list.Items) != 1 || list.Items[0].IPAllowlist != nil || list.MaxRobots != hookMaxRobots || list.BlockedReason != "" {
		t.Fatalf("list = %+v", list)
	}
	// 群主、群管理员看得到 IP 白名单，没设时是空数组（不是缺省）。
	if l := appWant[protocol.RobotListResponse](t, appDo(t, srv, appReq{method: http.MethodGet, path: robots, token: wq}), http.StatusOK); !l.CanManage ||
		len(l.Items) != 1 || l.Items[0].IPAllowlist == nil || len(*l.Items[0].IPAllowlist) != 0 {
		t.Fatalf("manager list = %+v", l)
	}
	create := protocol.RobotCreateRequest{Name: "部署通知", Format: protocol.RobotFormatNative}
	appErr(t, appDo(t, srv, appReq{method: http.MethodPost, path: robots, token: zw, body: create}), http.StatusForbidden, protocol.CodeForbidden)
	appErr(t, appDo(t, srv, appReq{method: http.MethodGet, path: robots, token: zm}), http.StatusForbidden, protocol.CodeNotMember)
	appErr(t, appDo(t, srv, appReq{method: http.MethodGet, path: "/api/v1/convs/2048/robots", token: wq}), http.StatusNotFound, protocol.CodeNotFound)
	appErr(t, appDo(t, srv, appReq{method: http.MethodPost, path: robots, token: wq,
		body: protocol.RobotCreateRequest{Name: strings.Repeat("长", 17), Format: "slack"}}), http.StatusBadRequest, protocol.CodeInvalidRequest)

	// 群主添加：返回 Webhook 地址，能推送。
	made := appWant[protocol.RobotCreateResponse](t, appDo(t, srv, appReq{method: http.MethodPost, path: robots, token: wq, body: create}),
		http.StatusCreated)
	if !strings.HasPrefix(made.Credentials.WebhookURL, srv.URL+"/hooks/robot/") || made.Credentials.SignSecret != "" ||
		made.Robot.Status != protocol.RobotStatusActive || made.Robot.CreatedBy.ID != 9 {
		t.Fatalf("made = %+v", made)
	}
	hookWant(t, hookPost(t, srv, made.Credentials.WebhookURL, `{"kind":"text","content":{"text":"x"}}`), http.StatusOK, "")
	one := robots + "/" + strconv.FormatInt(made.Robot.ID, 10)

	// 重置地址：旧地址立即失效。
	reset := appWant[protocol.RobotCredentials](t, appDo(t, srv, appReq{method: http.MethodPost, path: one + "/reset-key", token: wq}), http.StatusOK)
	hookWant(t, hookPost(t, srv, made.Credentials.WebhookURL, `{"kind":"text","content":{"text":"x"}}`), http.StatusNotFound, protocol.CodeNotFound)
	hookWant(t, hookPost(t, srv, reset.WebhookURL, `{"kind":"text","content":{"text":"x"}}`), http.StatusOK, "")

	// 签名：没开时不能重置密钥；打开时返回新密钥。
	appErr(t, appDo(t, srv, appReq{method: http.MethodPost, path: one + "/reset-sign-secret", token: wq}), http.StatusBadRequest, protocol.CodeInvalidRequest)
	on := true
	upd := appWant[protocol.RobotUpdateResponse](t, appDo(t, srv, appReq{method: http.MethodPatch, path: one, token: wq,
		body: protocol.RobotUpdateRequest{SignEnabled: &on}}), http.StatusOK)
	if upd.Credentials == nil || !strings.HasPrefix(upd.Credentials.SignSecret, "SEC") || len(upd.Credentials.SignSecret) != 67 || !upd.Robot.SignEnabled {
		t.Fatalf("update = %+v", upd)
	}
	hookWant(t, hookPost(t, srv, reset.WebhookURL, `{"kind":"text","content":{"text":"x"}}`), http.StatusUnauthorized, protocol.CodeRobotSignInvalid)
	hookWant(t, hookPost(t, srv, hookSigned(reset.WebhookURL, upd.Credentials.SignSecret, clk.now()), `{"kind":"text","content":{"text":"x"}}`),
		http.StatusOK, "")
	sec := appWant[protocol.RobotCredentials](t, appDo(t, srv, appReq{method: http.MethodPost, path: robots + "/12/reset-sign-secret", token: wq}),
		http.StatusOK)
	alarm := "/hooks/robot/" + hookAlarmKey
	hookWant(t, hookPost(t, srv, hookSigned(alarm, hookAlarmSecret, clk.now()), `{"msgtype":"text","text":{"content":"x"}}`),
		http.StatusUnauthorized, protocol.CodeRobotSignInvalid)
	hookWant(t, hookPost(t, srv, hookSigned(alarm, sec.SignSecret, clk.now()), `{"msgtype":"text","text":{"content":"x"}}`), http.StatusOK, "")

	// 停用、启用；系统管理员停用的群主不能自行启用。
	appWant[protocol.Robot](t, appDo(t, srv, appReq{method: http.MethodPost, path: one + "/disable", token: wq}), http.StatusOK)
	hookWant(t, hookPost(t, srv, reset.WebhookURL, `{}`), http.StatusForbidden, protocol.CodeRobotDisabled)
	appWant[protocol.Robot](t, appDo(t, srv, appReq{method: http.MethodPost, path: one + "/enable", token: wq}), http.StatusOK)
	adminOne := "/api/v1/admin/robots/" + strconv.FormatInt(made.Robot.ID, 10)
	appErr(t, appDo(t, srv, appReq{method: http.MethodPost, path: adminOne + "/disable", token: zw}), http.StatusForbidden, protocol.CodeForbidden)
	dis := appWant[protocol.Robot](t, appDo(t, srv, appReq{method: http.MethodPost, path: adminOne + "/disable", token: wq}), http.StatusOK)
	if !dis.DisabledByAdmin || dis.Status != protocol.RobotStatusDisabled {
		t.Fatalf("admin disable = %+v", dis)
	}
	appErr(t, appDo(t, srv, appReq{method: http.MethodPost, path: one + "/enable", token: wq}), http.StatusForbidden, protocol.CodeRobotDisabledByAdmin)
	appWant[protocol.Robot](t, appDo(t, srv, appReq{method: http.MethodPost, path: adminOne + "/enable", token: wq}), http.StatusOK)

	// 后台列表。
	adm := appWant[protocol.RobotAdminListResponse](t, appDo(t, srv, appReq{method: http.MethodGet, path: "/api/v1/admin/robots?conv_id=1101",
		token: wq}), http.StatusOK)
	if len(adm.Items) != 2 || adm.Items[0].Conv.Name != "项目周会" || adm.Items[0].TodayCount != 3 {
		t.Fatalf("admin list = %+v", adm)
	}
	appErr(t, appDo(t, srv, appReq{method: http.MethodGet, path: "/api/v1/admin/robots?status=deleted", token: wq}),
		http.StatusBadRequest, protocol.CodeInvalidRequest)

	set := appWant[protocol.RobotSettings](t, appDo(t, srv, appReq{method: http.MethodPut, path: "/api/v1/admin/robots/settings", token: wq,
		body: protocol.RobotSettings{Enabled: true, Scope: protocol.RobotScopeAll, DeptIDs: []int64{4}}}), http.StatusOK)
	if len(set.DeptIDs) != 0 { // 所有群可用时不保存部门
		t.Fatalf("settings = %+v", set)
	}

	// 上限 10 个。
	for i := 0; i < hookMaxRobots-2; i++ {
		appWant[protocol.RobotCreateResponse](t, appDo(t, srv, appReq{method: http.MethodPost, path: robots, token: wq, body: create}), http.StatusCreated)
	}
	appErr(t, appDo(t, srv, appReq{method: http.MethodPost, path: robots, token: wq, body: create}), http.StatusConflict, protocol.CodeRobotLimitReached)

	// 删除后地址失效，机器人信息里是 deleted。
	if r := appDo(t, srv, appReq{method: http.MethodDelete, path: one, token: wq}); r.status != http.StatusNoContent {
		t.Fatalf("delete = %d %s", r.status, r.body)
	}
	hookWant(t, hookPost(t, srv, reset.WebhookURL, `{}`), http.StatusNotFound, protocol.CodeNotFound)
	lk := appWant[protocol.OpenLookupResponse](t, appDo(t, srv, appReq{method: http.MethodGet,
		path: "/api/v1/apps/lookup?robot_ids=" + strconv.FormatInt(made.Robot.ID, 10), token: zw}), http.StatusOK)
	if len(lk.Robots) != 1 || lk.Robots[0].Status != protocol.RobotStatusDeleted {
		t.Fatalf("lookup = %+v", lk)
	}
	appErr(t, appDo(t, srv, appReq{method: http.MethodPatch, path: one, token: wq, body: protocol.RobotUpdateRequest{}}),
		http.StatusNotFound, protocol.CodeNotFound)

	// 群解散后机器人都看不到、改不了，也不能推送。
	if r := appDo(t, srv, appReq{method: http.MethodPost, path: "/api/v1/convs/1101/dissolve", token: wq}); r.status >= 300 {
		t.Fatalf("dissolve = %d %s", r.status, r.body)
	}
	appErr(t, appDo(t, srv, appReq{method: http.MethodGet, path: robots, token: wq}), http.StatusNotFound, protocol.CodeNotFound)
	appErr(t, appDo(t, srv, appReq{method: http.MethodPost, path: "/api/v1/admin/robots/12/disable", token: wq}), http.StatusNotFound, protocol.CodeNotFound)
	hookWant(t, hookPost(t, srv, alarm, `{}`), http.StatusNotFound, protocol.CodeNotFound)
	if left := appWant[protocol.RobotAdminListResponse](t, appDo(t, srv, appReq{method: http.MethodGet, path: "/api/v1/admin/robots", token: wq}),
		http.StatusOK); len(left.Items) != 1 || left.Items[0].Robot.ID != 13 {
		t.Fatalf("解散后 = %+v", left)
	}
}

func TestHookSettings(t *testing.T) {
	_, srv, clk := appTestServer(t)
	wq, lina := appLogin(t, srv, "IT0021"), appLogin(t, srv, "IT0002")
	put := func(set protocol.RobotSettings) appResult {
		return appDo(t, srv, appReq{method: http.MethodPut, path: "/api/v1/admin/robots/settings", token: wq, body: set})
	}
	build := "/hooks/robot/" + hookBuildKey
	create := protocol.RobotCreateRequest{Name: "部署通知", Format: protocol.RobotFormatDingTalk}

	appErr(t, appDo(t, srv, appReq{method: http.MethodGet, path: "/api/v1/admin/robots/settings", token: lina}), http.StatusForbidden, protocol.CodeForbidden)
	set := appWant[protocol.RobotSettings](t, appDo(t, srv, appReq{method: http.MethodGet, path: "/api/v1/admin/robots/settings", token: wq}), http.StatusOK)
	if !set.Enabled || set.Scope != protocol.RobotScopeAll || set.DeptIDs == nil {
		t.Fatalf("settings = %+v", set)
	}
	appErr(t, put(protocol.RobotSettings{Enabled: true, Scope: protocol.RobotScopeDepts}), http.StatusBadRequest, protocol.CodeInvalidRequest)

	// 全局关闭。
	appWant[protocol.RobotSettings](t, put(protocol.RobotSettings{Enabled: false, Scope: protocol.RobotScopeAll}), http.StatusOK)
	list := appWant[protocol.RobotListResponse](t, appDo(t, srv, appReq{method: http.MethodGet, path: "/api/v1/convs/1024/robots", token: lina}), http.StatusOK)
	if !list.CanManage || list.BlockedReason != protocol.CodeFeatureDisabled || len(list.Items) != 1 {
		t.Fatalf("list = %+v", list)
	}
	appErr(t, appDo(t, srv, appReq{method: http.MethodPost, path: "/api/v1/convs/1024/robots", token: lina, body: create}),
		http.StatusForbidden, protocol.CodeFeatureDisabled)
	hookWant(t, hookPost(t, srv, build, `{}`), http.StatusForbidden, protocol.CodeFeatureDisabled)

	// 只允许综合办公室：信息技术部的群不能用。
	got := appWant[protocol.RobotSettings](t, put(protocol.RobotSettings{Enabled: true, Scope: protocol.RobotScopeDepts, DeptIDs: []int64{4}}), http.StatusOK)
	if len(got.Depts) != 1 || got.Depts[0].Name != "综合办公室" {
		t.Fatalf("settings = %+v", got)
	}
	hookWant(t, hookPost(t, srv, build, `{}`), http.StatusForbidden, protocol.CodeRobotDeptNotAllowed)
	appErr(t, appDo(t, srv, appReq{method: http.MethodPost, path: "/api/v1/convs/1101/robots", token: wq, body: create}),
		http.StatusForbidden, protocol.CodeRobotDeptNotAllowed)

	// 允许信息技术部（含下级部门）后恢复。
	appWant[protocol.RobotSettings](t, put(protocol.RobotSettings{Enabled: true, Scope: protocol.RobotScopeDepts, DeptIDs: []int64{3}}), http.StatusOK)
	hookWant(t, hookPost(t, srv, build, `{"kind":"text","content":{"text":"x"}}`), http.StatusOK, "")
	made := appWant[protocol.RobotCreateResponse](t, appDo(t, srv, appReq{method: http.MethodPost, path: "/api/v1/convs/1101/robots", token: wq,
		body: protocol.RobotCreateRequest{Name: "钉钉", Format: protocol.RobotFormatDingTalk, SignEnabled: true, IPAllowlist: []string{"::ffff:127.0.0.1/128"}}}),
		http.StatusCreated)
	dd := `{"msgtype":"text","text":{"content":"值班提醒"},"at":{"atMobiles":["13800000002"],"isAtAll":true}}`
	ok := hookWant(t, hookPost(t, srv, hookSigned(made.Credentials.WebhookURL, made.Credentials.SignSecret, clk.now()), dd), http.StatusOK, "")
	if ok.MessageID == "" {
		t.Fatal("no message id")
	}
	ips := []string{"10.9.9.9"}
	appWant[protocol.RobotUpdateResponse](t, appDo(t, srv, appReq{method: http.MethodPatch, token: wq,
		path: "/api/v1/convs/1101/robots/" + strconv.FormatInt(made.Robot.ID, 10), body: protocol.RobotUpdateRequest{IPAllowlist: &ips}}), http.StatusOK)
	hookWant(t, hookPost(t, srv, made.Credentials.WebhookURL, dd), http.StatusForbidden, protocol.CodeRobotIPNotAllowed)
}
