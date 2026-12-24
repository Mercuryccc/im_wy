package open

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"im/server/internal/auth"
	"im/server/internal/protocol"
)

func TestRobotEdit(t *testing.T) {
	e := newEnv(t)
	var made protocol.RobotCreateResponse
	e.as(t, wang, "POST", alarmRobots, watchdog, 201, &made)
	one := fmt.Sprintf("%s/%d", alarmRobots, made.Robot.ID)
	stored := func() (key, sign string) {
		t.Helper()
		if err := e.conn.QueryRow("SELECT COALESCE(HEX(key_hash), ''), COALESCE(HEX(sign_secret_enc), '') FROM robots WHERE id = ?", made.Robot.ID).Scan(&key, &sign); err != nil {
			t.Fatal(err)
		}
		return key, sign
	}
	key0, sign0 := stored()
	changed := func(l auth.AuditEntry) string {
		c, _ := l.Detail["changes"].(map[string]any)
		return fmt.Sprint(c["sign_enabled"])
	}

	var up protocol.RobotUpdateResponse
	e.as(t, wang, "PATCH", one, `{"name":"巡检","sign_enabled":false,"ip_allowlist":[]}`, 200, &up)
	if r := up.Robot; r.Name != "巡检" || r.Desc != "巡检脚本" || r.Format != "wecom" || r.SignEnabled || len(*r.IPAllowlist) != 0 || up.Credentials != nil {
		t.Errorf("修改后 = %+v %+v", r, up.Credentials)
	}
	if key, sign := stored(); key != key0 || sign != "" {
		t.Error("关闭签名应删掉密钥、不动地址")
	}
	if l := e.audits[len(e.audits)-1]; l.Action != "open.robot.update" || l.TargetLabel != "巡检" || changed(l) != "[true false]" {
		t.Errorf("操作日志 = %+v", l)
	}
	n := len(e.audits)
	e.as(t, wang, "PATCH", one, `{"name":" 巡检 "}`, 200, nil)
	if len(e.audits) != n {
		t.Error("没有变化时不应写日志")
	}
	if code := e.as(t, wang, "POST", one+"/reset-sign-secret", "", 400, nil); code != "invalid_request" {
		t.Errorf("没开签名时重置 = %s", code)
	}
	e.as(t, wang, "PATCH", one, `{"sign_enabled":true}`, 200, &up)
	if up.Credentials == nil || up.Credentials.WebhookURL != "" || !strings.HasPrefix(up.Credentials.SignSecret, "SEC") || up.Credentials.SignSecret == made.Credentials.SignSecret {
		t.Errorf("重新开启签名 = %+v", up.Credentials)
	}
	if l := e.audits[len(e.audits)-1]; changed(l) != "[false true]" {
		t.Errorf("开启签名的日志 = %+v", l)
	}
	_, sign1 := stored()

	var c protocol.RobotCredentials
	e.as(t, wang, "POST", one+"/reset-sign-secret", "", 200, &c)
	key2, sign2 := stored()
	if c.SignSecret == "" || c.SignSecret == up.Credentials.SignSecret || c.WebhookURL != "" || sign2 == sign1 || sign2 == sign0 || key2 != key0 {
		t.Errorf("重置签名密钥 = %+v", c)
	}
	c = protocol.RobotCredentials{}
	e.as(t, wang, "POST", one+"/reset-key", "", 200, &c)
	if key, sign := stored(); !strings.HasPrefix(c.WebhookURL, "https://im.local/hooks/robot/") || c.WebhookURL == made.Credentials.WebhookURL || c.SignSecret != "" || key == key0 || sign != sign2 {
		t.Errorf("重置地址 = %+v", c)
	}

	var r protocol.Robot
	if e.as(t, wang, "POST", one+"/disable", "", 200, &r); r.Status != "disabled" || r.DisabledByAdmin {
		t.Errorf("停用 = %+v", r)
	}
	n = len(e.audits)
	e.as(t, wang, "POST", one+"/disable", "", 200, nil) // 再停用一次什么也不做
	if len(e.audits) != n {
		t.Error("重复停用不应写日志")
	}
	if e.as(t, wang, "POST", one+"/enable", "", 200, &r); r.Status != "active" {
		t.Errorf("启用 = %+v", r)
	}
	e.exec(t, "UPDATE robots SET disabled_at = ?, disabled_by_admin = TRUE WHERE id = ?", t0, made.Robot.ID)
	if code := e.as(t, wang, "POST", one+"/enable", "", 403, nil); code != "robot_disabled_by_admin" {
		t.Errorf("启用管理员停用的 = %s", code)
	}
	if e.as(t, wang, "POST", one+"/disable", "", 200, &r); !r.DisabledByAdmin {
		t.Error("群主再停用不应把管理员停用的改成自己停用的")
	}

	e.as(t, li, "PUT", "/admin/robots/settings", `{"enabled":false,"scope":"all"}`, 200, nil)
	if code := e.as(t, wang, "PATCH", one, `{"name":"x"}`, 403, nil); code != "feature_disabled" {
		t.Errorf("全局关闭时修改 = %s", code)
	}
	for _, x := range []struct{ method, path string }{{"PATCH", ""}, {"POST", "/disable"}, {"POST", "/enable"}, {"POST", "/reset-key"}, {"POST", "/reset-sign-secret"}, {"DELETE", ""}} {
		if code := e.as(t, li, x.method, one+x.path, "{}", 403, nil); code != "forbidden" {
			t.Errorf("普通成员 %s %s = %s", x.method, x.path, code)
		}
		if code := e.as(t, wang, x.method, alarmRobots+"/999"+x.path, "{}", 404, nil); code != "not_found" {
			t.Errorf("不存在的 %s %s = %s", x.method, x.path, code)
		}
	}
	e.as(t, wang, "DELETE", one, "", 204, nil) // 全局关闭、管理员停用的也能删
	if key, sign := stored(); key != "" || sign != "" {
		t.Error("删除后不应留着地址和密钥")
	}
	if l := e.audits[len(e.audits)-1]; l.Action != "open.robot.delete" || l.TargetLabel != "巡检" || l.Detail["format"] != "wecom" || l.Detail["sign_enabled"] != true || l.Detail["ip_allowlist"] == nil || l.Detail["conv_id"] == nil {
		t.Errorf("删除的日志 = %+v", l)
	}
	var list protocol.RobotListResponse
	if e.as(t, wang, "GET", alarmRobots, "", 200, &list); len(list.Items) != 0 {
		t.Errorf("删除后的列表 = %+v", list.Items)
	}
	e.as(t, wang, "DELETE", one, "", 404, nil)
	raw, _ := json.Marshal(e.audits)
	for _, secret := range []string{c.WebhookURL[len(c.WebhookURL)-43:], made.Credentials.SignSecret, up.Credentials.SignSecret} {
		if strings.Contains(string(raw), secret) {
			t.Error("操作日志里有地址或密钥")
		}
	}
}
