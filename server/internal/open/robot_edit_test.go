package open

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"im/server/internal/protocol"
)

const watchdog = `{"name":" 告警机器人 ","desc":"巡检脚本","format":"wecom","sign_enabled":true,"ip_allowlist":["10.10.2.15","10.10.2.15/32"]}`

func TestRobotCreate(t *testing.T) {
	e := newEnv(t)
	var made protocol.RobotCreateResponse
	e.as(t, wang, "POST", alarmRobots, watchdog, 201, &made)
	r, c := made.Robot, made.Credentials
	if r.ID == 0 || r.ConvID != alarm || r.Name != "告警机器人" || r.Desc != "巡检脚本" || r.Format != "wecom" || !r.SignEnabled || !slices.Equal(*r.IPAllowlist, []string{"10.10.2.15"}) ||
		r.Status != "active" || r.DisabledByAdmin || r.CreatedBy != (protocol.UserRef{ID: wang, DisplayName: "王强"}) || !r.CreatedAt.Equal(t0) || r.LastPushedAt != nil {
		t.Errorf("机器人 = %+v", r)
	}
	if !regexp.MustCompile(`^https://im\.local/hooks/robot/[\w-]{43}$`).MatchString(c.WebhookURL) || !regexp.MustCompile(`^SEC[0-9a-f]{64}$`).MatchString(c.SignSecret) {
		t.Errorf("凭证 = %+v", c)
	}
	raw, _ := json.Marshal(e.audits)
	if l := e.audits[0]; l.Action != "open.robot.create" || l.ActorID != wang || l.Role != "user" || l.Target != fmt.Sprintf("robot:%d", r.ID) || l.TargetLabel != "告警机器人" ||
		l.Detail["conv_name"] != "监控告警群" || strings.Contains(string(raw), c.SignSecret) || strings.Contains(string(raw), c.WebhookURL[len(c.WebhookURL)-43:]) {
		t.Errorf("操作日志 = %s", raw)
	}
	var stored string
	if err := e.conn.QueryRow("SELECT CONCAT(HEX(key_hash), HEX(sign_secret_enc)) FROM robots").Scan(&stored); err != nil || strings.Contains(stored, fmt.Sprintf("%X", c.SignSecret)) {
		t.Errorf("库里存了明文：%s %v", stored, err)
	}

	var list protocol.RobotListResponse
	e.as(t, wang, "GET", alarmRobots, "", 200, &list)
	if !list.CanManage || list.MaxRobots != 10 || list.BlockedReason != "" || len(list.Items) != 1 || list.Items[0].IPAllowlist == nil {
		t.Errorf("群主看到 %+v", list)
	}
	list = protocol.RobotListResponse{}
	e.as(t, li, "GET", alarmRobots, "", 200, &list)
	if list.CanManage || len(list.Items) != 1 || list.Items[0].IPAllowlist != nil {
		t.Errorf("普通成员看到 %+v", list)
	}

	for _, x := range []struct {
		user       int64
		path, body string
		want       int
		code       string
	}{
		{li, alarmRobots, watchdog, 403, "forbidden"}, {chen, alarmRobots, watchdog, 403, "not_member"},
		{wang, "/convs/1032/robots", watchdog, 404, "not_found"}, {wang, "/convs/1033/robots", watchdog, 404, "not_found"}, {wang, "/convs/x/robots", watchdog, 404, "not_found"},
		{wang, alarmRobots, `{"name":"","format":"native"}`, 400, "invalid_request"}, {wang, alarmRobots, `{"name":"一二三四五六七八九十一二三四五六七","format":"native"}`, 400, "invalid_request"},
		{wang, alarmRobots, `{"name":"a","format":"slack"}`, 400, "invalid_request"}, {wang, alarmRobots, `{"name":"a","format":"native","ip_allowlist":["x"]}`, 400, "invalid_request"},
		{wang, alarmRobots, `{"name":"a","format":"native","desc":"` + strings.Repeat("长", 33) + `"}`, 400, "invalid_request"},
	} {
		if code := e.as(t, x.user, "POST", x.path, x.body, x.want, nil); code != x.code {
			t.Errorf("%d %s %s = %s，应为 %s", x.user, x.path, x.body, code, x.code)
		}
	}
	e.exec(t, "UPDATE conversation_members SET role = 'admin' WHERE conv_id = ? AND user_id = ?", alarm, li)
	for i := range 9 { // 群管理员也能加；不填说明、不开签名
		made = protocol.RobotCreateResponse{}
		if e.as(t, li, "POST", alarmRobots, fmt.Sprintf(`{"name":"机器人%d","format":"native"}`, i), 201, &made); made.Credentials.SignSecret != "" || made.Robot.SignEnabled {
			t.Errorf("没开签名 = %+v", made)
		}
	}
	if code := e.as(t, li, "POST", alarmRobots, watchdog, 409, nil); code != "robot_limit_reached" {
		t.Errorf("第 11 个 = %s", code)
	}
	for body, reason := range map[string]string{`{"enabled":true,"scope":"depts","dept_ids":[4]}`: "robot_dept_not_allowed", `{"enabled":false,"scope":"all"}`: "feature_disabled"} {
		e.as(t, li, "PUT", "/admin/robots/settings", body, 200, nil)
		if code := e.as(t, wang, "POST", alarmRobots, watchdog, 403, nil); code != reason {
			t.Errorf("%s 时添加 = %s", body, code)
		}
	}
}
