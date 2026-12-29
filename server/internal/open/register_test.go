package open

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/file"
	"im/server/internal/httpapi"
	"im/server/internal/protocol"
	"im/server/internal/ratelimit"
)

const inspect = `{"name":" 巡检脚本 ","desc":"机房巡检","contact":"信息技术部","scopes":["msg:send","msg:send"],"visible_scope":{"all":false,"dept_ids":[3,3],"user_ids":[]},
	"group_ids":[1031],"ip_allowlist":["10.10.2.9/24","::ffff:10.0.0.5"]}`

func TestCreateApp(t *testing.T) {
	e := newEnv(t)
	var got protocol.OpenAppCreateResponse
	e.call(t, "POST", "", inspect, 201, &got)
	a := got.App
	if a.ID != 1001 || !strings.HasPrefix(a.AppID, "app") || len(a.AppID) != 15 || a.Name != "巡检脚本" || a.Status != protocol.OpenAppStatusActive || a.CreatedBy.ID != li ||
		!a.CreatedAt.Equal(t0) || fmt.Sprint(a.Scopes, a.VisibleScope.DeptIDs, a.IPAllowlist) != "[msg:send] [3] [10.10.2.0/24 10.0.0.5]" {
		t.Errorf("应用 = %+v", a)
	}
	if !strings.HasPrefix(got.AppSecret, "sk_") || len(got.AppSecret) != 46 || a.SecretLast4 != got.AppSecret[42:] {
		t.Errorf("凭证 = %q，末 4 位 %q", got.AppSecret, a.SecretLast4)
	}
	var enc string
	if err := e.conn.QueryRow("SELECT secret_enc FROM apps WHERE id = 1001").Scan(&enc); err != nil || strings.Contains(enc, got.AppSecret) {
		t.Errorf("凭证要加密保存：%v", err)
	}
	if len(e.audits) != 1 {
		t.Fatalf("操作日志 = %+v", e.audits)
	}
	log := e.audits[0]
	if raw, _ := json.Marshal(log.Detail); log.Action != "open.app.create" || log.ActorID != li || log.Role != "sysadmin" || log.Target != "app:1001" ||
		!strings.Contains(string(raw), `"dept_ids":[3]`) || strings.Contains(string(raw), got.AppSecret) {
		t.Errorf("操作日志 = %+v", log)
	}

	e.call(t, "POST", "", `{"app_id":"sso-test","name":"测试系统","scopes":["sso:login"],"visible_scope":{"all":true,"dept_ids":[3]},"sso_protocol":"oidc","oidc_public_client":true,
		"redirect_uris":["https://sso.example.local/cb?x=1"],"logout_url":"https://sso.example.local/out","home_url":"https://sso.example.local/"}`, 201, &got)
	if a := got.App; a.AppID != "sso-test" || !a.VisibleScope.All || len(a.VisibleScope.DeptIDs) != 0 || a.HomeURL != "https://sso.example.local/" || !a.OIDCPublicClient {
		t.Errorf("单点登录应用 = %+v", a)
	}
	e.call(t, "POST", "", `{"name":"上传","scopes":["file:upload"],"ip_allowlist":["10.0.0.1"]}`, 201, nil) // 只上传文件的可以不选可见范围
	for body, code := range map[string]string{
		`{"app_id":"sso-test","name":"别的","scopes":["file:upload"],"ip_allowlist":["10.0.0.1"]}`: "app_id_taken",
		`{"name":"巡检脚本","scopes":["file:upload"],"ip_allowlist":["10.0.0.1"]}`:                   "conflict",
		`{"name":"ai 助手","scopes":["file:upload"],"ip_allowlist":["10.0.0.1"]}`:                  "conflict", // 自带应用的名称，不分大小写
	} {
		if got := e.call(t, "POST", "", body, 409, nil); !strings.Contains(got, `"code":"`+code+`"`) {
			t.Errorf("%s = %s", body, got)
		}
	}
	if len(e.audits) != 3 {
		t.Errorf("没有登记成的不写操作日志：%d 条", len(e.audits))
	}
	e.call(t, "POST", "", `{"name":"`+strings.Repeat("长", maxBodyBytes/3)+`"}`, 413, nil)
}

// 事务里不再向连接池要第二条连接：同时来的请求一多，那样会把连接占满、互相等死。
func TestOneConnection(t *testing.T) {
	e := newEnv(t)
	e.conn.SetMaxOpenConns(1)
	app, _ := e.register(t, inspect)
	one := fmt.Sprintf("/%d", app.App.ID)
	e.call(t, "PATCH", one, `{"visible_scope":{"dept_ids":[4],"user_ids":[21]},"group_ids":[1031]}`, 200, nil)
	e.call(t, "POST", one+"/rotate-secret", "", 200, nil)
	e.call(t, "POST", one+"/disable", "", 200, nil)
	made, path := e.robot(t, `{"name":"告警机器人","format":"wecom"}`)
	robot := fmt.Sprintf("/%d", made.Robot.ID)
	e.as(t, wang, "PATCH", alarmRobots+robot, `{"desc":"值班"}`, 200, nil)
	e.as(t, wang, "POST", alarmRobots+robot+"/reset-key", "", 200, nil)
	e.hook(t, path, pushText, 404, "not_found")
	e.as(t, li, "POST", adminRobots+robot+"/disable", "", 200, nil)
	e.as(t, li, "POST", adminRobots+robot+"/enable", "", 200, nil)
	e.as(t, wang, "DELETE", alarmRobots+robot, "", 204, nil)
	// 不相干的人、没有的群：照样不占着连接
	e.as(t, chen, "POST", alarmRobots, `{"name":"a","format":"native"}`, 403, nil)
	e.as(t, li, "POST", alarmRobots, `{"name":"a","format":"native"}`, 403, nil)
	e.as(t, li, "POST", "/convs/99999/robots", `{"name":"a","format":"native"}`, 404, nil)
}

// 不是群主、群管理员的人不锁群：群里正在发消息、群被锁着的时候也马上回绝。
func TestStrangerDoesNotLock(t *testing.T) {
	e := newEnv(t)
	tx, err := e.conn.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec("SELECT id FROM conversations WHERE id = ? FOR UPDATE", alarm); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second) // 群一直锁着，去锁群的话等到这时也等不到
	defer cancel()
	for _, user := range []int64{li, chen} {
		var fail *Error
		if _, err := e.svc.CreateRobot(ctx, Actor{UserID: user}, alarm, "", protocol.RobotCreateRequest{Name: "a", Format: "native"}); !errors.As(err, &fail) || fail.Status != 403 {
			t.Errorf("用户 %d = %v", user, err)
		}
	}
}

func TestRobotManageLimit(t *testing.T) {
	e := newEnv(t)
	h := NewHandler(e.svc, func(*gin.Context) {}, nil, func(*gin.Context) int64 { return e.me })
	h.SetLimiter(ratelimit.New(e, nil, nil))
	e.h = httpapi.NewRouter(h.Register)
	e.busy = "robot.manage"
	if code := e.as(t, wang, "POST", alarmRobots, `{"name":"a","format":"native"}`, 429, nil); code != "rate_limited" {
		t.Errorf("添加 = %s", code)
	}
	e.as(t, wang, "DELETE", alarmRobots+"/1", "", 429, nil)
	e.as(t, wang, "GET", alarmRobots, "", 200, nil) // 看列表不限
}

func TestCreateAppInvalid(t *testing.T) {
	e := newEnv(t)
	for body, want := range map[string]string{
		`{`:  `{"body":"invalid_json"}`,
		`{}`: `{"name":"required","scopes":"required"}`,
		`{"app_id":"1x","name":"` + strings.Repeat("长", 33) + `","desc":"` + strings.Repeat("长", 65) + `","scopes":["org:write"],"visible_scope":{"all":true}}`: `{"app_id":"invalid","desc":"too_long","name":"too_long","scopes":"invalid"}`,
		`{"name":"a","scopes":["contact:read"]}`: `{"ip_allowlist":"required","visible_scope":"required"}`,
		`{"name":"a","scopes":["contact:read"],"ip_allowlist":["10.0.0.300"],"visible_scope":{"dept_ids":[5],"user_ids":[99]},"group_ids":[1031]}`: `{"group_ids":"not_allowed","ip_allowlist":"invalid",` +
			`"visible_scope.dept_ids":"not_found","visible_scope.user_ids":"not_found"}`,
		`{"name":"a","scopes":["msg:send"],"ip_allowlist":["10.0.0.1"],"visible_scope":{"all":true},"group_ids":[1032]}`:                                  `{"group_ids":"not_found"}`, // 已解散
		`{"name":"a","scopes":["msg:send"],"ip_allowlist":["10.0.0.1"],"visible_scope":{"all":true},"group_ids":[1033]}`:                                  `{"group_ids":"not_found"}`, // 单聊
		`{"name":"a","scopes":["msg:send"],"ip_allowlist":["10.0.0.1"],"visible_scope":{"all":true},"sso_protocol":"cas","oidc_public_client":true}`:      `{"oidc_public_client":"not_allowed","sso_protocol":"not_allowed"}`,
		`{"name":"a","scopes":["sso:login"],"visible_scope":{"all":true}}`:                                                                                `{"redirect_uris":"required","sso_protocol":"required"}`,
		`{"name":"a","scopes":["sso:login"],"visible_scope":{"all":true},"sso_protocol":"saml","redirect_uris":["http://a.local"]}`:                       `{"redirect_uris":"invalid","sso_protocol":"invalid"}`,
		`{"name":"a","scopes":["sso:login"],"visible_scope":{"all":true},"sso_protocol":"cas","redirect_uris":["https://a.local/?x=1"]}`:                  `{"redirect_uris":"invalid"}`,
		`{"name":"a","scopes":["sso:login"],"visible_scope":{"all":true},"sso_protocol":"oidc","redirect_uris":["https://a/"],"home_url":"https://a/#b"}`: `{"home_url":"invalid"}`,
	} {
		var got protocol.ErrorBody
		e.call(t, "POST", "", body, 400, &got)
		if fields, _ := json.Marshal(got.Err.Details["fields"]); string(fields) != want {
			t.Errorf("%.120s\n  得到 %s\n  应为 %s", body, fields, want)
		}
	}
}

// 白名单的条数按填的算，重复的也算。
func TestAllowlistCount(t *testing.T) {
	e := newEnv(t)
	ips := []string{"10.0.0.1", "10.0.0.1"}
	for i := range robotIPMax - 1 {
		ips = append(ips, fmt.Sprintf("10.0.1.%d", i+1))
	}
	raw, _ := json.Marshal(ips)
	if code := e.as(t, wang, "POST", alarmRobots, fmt.Sprintf(`{"name":"a","format":"native","ip_allowlist":%s}`, raw), 400, nil); code != "invalid_request" {
		t.Errorf("机器人 = %s", code)
	}
	for i := range ipMax - robotIPMax {
		ips = append(ips, fmt.Sprintf("10.0.2.%d", i+1))
	}
	raw, _ = json.Marshal(ips)
	if got := e.call(t, "POST", "", fmt.Sprintf(`{"name":"a","scopes":["file:upload"],"ip_allowlist":%s}`, raw), 400, nil); !strings.Contains(got, `"ip_allowlist":"too_many"`) {
		t.Errorf("应用 = %s", got)
	}
}

func TestUpdateApp(t *testing.T) {
	e := newEnv(t)
	e.call(t, "POST", "", inspect, 201, nil)
	e.call(t, "POST", "", `{"name":"上传","scopes":["file:upload"],"ip_allowlist":["10.0.0.1"]}`, 201, nil)
	e.audits, e.now = nil, t0.Add(time.Hour)
	var a protocol.OpenApp
	e.call(t, "PATCH", "/1001", `{"name":"巡检","visible_scope":{"dept_ids":[3],"user_ids":[9]},"contact":""}`, 200, &a)
	if a.Name != "巡检" || a.Desc != "机房巡检" || a.Contact != "" || len(*a.VisibleScope.Users) != 1 || !a.UpdatedAt.Equal(e.now) || !a.CreatedAt.Equal(t0) || a.GroupIDs[0] != alarm {
		t.Errorf("改后 = %+v", a)
	}
	if len(e.audits) != 1 || e.audits[0].Action != "open.app.update" {
		t.Fatalf("操作日志 = %+v", e.audits)
	}
	if raw, _ := json.Marshal(e.audits[0].Detail); string(raw) != `{"changes":{"contact":["信息技术部",null],"name":["巡检脚本","巡检"],"visible_scope.user_ids":[[],[9]]}}` {
		t.Errorf("改前改后 = %s", raw)
	}
	e.now = t0.Add(2 * time.Hour)
	if e.call(t, "PATCH", "/1001", `{"name":"巡检"}`, 200, &a); !a.UpdatedAt.Equal(t0.Add(time.Hour)) || len(e.audits) != 1 {
		t.Errorf("没有变化时不改时间、不写日志：%v，%d 条", a.UpdatedAt, len(e.audits))
	}

	// 选过的部门删除、群解散以后，改别的设置照常；新选的仍要检查。
	e.exec(t, "UPDATE conversation_members SET status = 'dissolved' WHERE conv_id = ?", alarm)
	e.call(t, "PATCH", "/1001", `{"desc":"改说明","group_ids":[1031]}`, 200, nil)
	for body, want := range map[string]string{
		`{"group_ids":[1031,1032]}`:              `"group_ids":"not_found"`,
		`{"scopes":["contact:read"]}`:            `"group_ids":"not_allowed"`,
		`{"ip_allowlist":[]}`:                    `"ip_allowlist":"required"`,
		`{"scopes":["msg:send","sso:login"]}`:    `"redirect_uris":"required","sso_protocol":"required"`,
		`{"visible_scope":{"dept_ids":[3,999]}}`: `"visible_scope.dept_ids":"not_found"`,
	} {
		if got := e.call(t, "PATCH", "/1001", body, 400, nil); !strings.Contains(got, want) {
			t.Errorf("%s = %s", body, got)
		}
	}
	e.call(t, "PATCH", "/1001", `{"name":"上传"}`, 409, nil)
	e.call(t, "PATCH", "/2", `{"name":"x"}`, 404, nil)
	e.call(t, "PATCH", "/1001", `{"scopes":["contact:read"],"group_ids":[]}`, 200, &a)
	if a.Scopes[0] != "contact:read" || a.GroupIDs == nil || len(a.GroupIDs) != 0 {
		t.Errorf("换权限 = %+v", a)
	}
}

func TestDisableAndRotate(t *testing.T) {
	e := newEnv(t)
	var got protocol.OpenAppCreateResponse
	e.call(t, "POST", "", inspect, 201, &got)
	e.audits, e.now = nil, t0.Add(time.Hour)
	var a protocol.OpenApp
	for range 2 { // 再停用一次什么也不做
		e.call(t, "POST", "/1001/disable", "", 200, &a)
		e.now = e.now.Add(time.Hour)
	}
	if a.Status != "disabled" || a.DisabledAt == nil || !a.DisabledAt.Equal(t0.Add(time.Hour)) || a.SecretLast4 != got.App.SecretLast4 {
		t.Errorf("停用后 = %+v", a)
	}
	tokens := func() (n int) {
		if err := e.conn.QueryRow("SELECT COUNT(*) FROM app_tokens").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	e.exec(t, "INSERT INTO app_tokens (token_hash, app_id, expires_at) VALUES (REPEAT('a', 32), 1001, ?), (REPEAT('b', 32), 1002, ?)", e.now.Add(2*time.Hour), e.now)
	if e.call(t, "POST", "/1001/disable", "", 200, nil); tokens() != 2 {
		t.Error("停用时令牌留着：带着它们的请求要返回 app_disabled")
	}
	if e.call(t, "POST", "/1001/enable", "", 200, &a); a.Status != "active" || a.DisabledAt != nil || tokens() != 1 {
		t.Errorf("启用后 = %+v，令牌 %d 个", a, tokens())
	}
	secrets := []string{got.AppSecret}
	for i := range 2 {
		var r protocol.OpenAppRotateSecretResponse
		if e.call(t, "POST", "/1001/rotate-secret", "", 200, &r); !r.OldSecretExpiresAt.Equal(e.now.Add(24*time.Hour)) || r.AppSecret == secrets[i] {
			t.Errorf("轮换 = %+v", r)
		}
		secrets = append(secrets, r.AppSecret)
	}
	var now, old []byte
	if err := e.conn.QueryRow("SELECT secret_enc, old_secret_enc FROM apps WHERE id = 1001").Scan(&now, &old); err != nil {
		t.Fatal(err)
	}
	for i, enc := range [][]byte{now, old} { // 只留一个旧的
		if plain, err := e.svc.Sealer.(*file.KEK).Open("app_secret:"+got.App.AppID, enc); err != nil || string(plain) != secrets[2-i] {
			t.Errorf("第 %d 个凭证 = %q %v", i, plain, err)
		}
	}
	if e.call(t, "GET", "/1001", "", 200, &a); a.SecretLast4 != secrets[2][42:] || a.OldSecretExpiresAt == nil {
		t.Errorf("轮换后 = %+v", a)
	}
	var actions []string
	for _, l := range e.audits {
		actions = append(actions, strings.TrimPrefix(l.Action, "open.app."))
		if raw, _ := json.Marshal(l); strings.Contains(string(raw), "sk_") {
			t.Errorf("日志里有凭证：%s", raw)
		}
	}
	if fmt.Sprint(actions) != "[disable enable secret_rotate secret_rotate]" {
		t.Errorf("操作日志 = %v", actions)
	}
	for _, p := range []string{"disable", "enable", "rotate-secret"} {
		e.call(t, "POST", "/999/"+p, "", 404, nil)
	}
}
