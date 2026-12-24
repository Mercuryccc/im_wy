package open

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"im/server/internal/protocol"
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
