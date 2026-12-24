package open

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"im/server/internal/protocol"
)

// as 以 user 的身份调用 /api/v1 下的接口，返回错误码。
func (e *env) as(t *testing.T, user int64, method, path, body string, want int, out any) string {
	t.Helper()
	e.me = user
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, "https://im.local/api/v1"+path, strings.NewReader(body))
	e.h.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%d %s %s %s = %d %s，应为 %d", user, method, path, body, w.Code, w.Body, want)
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
	var bad protocol.ErrorBody
	_ = json.Unmarshal(w.Body.Bytes(), &bad)
	return bad.Err.Code
}

const alarmRobots = "/convs/1031/robots"

func TestRobotList(t *testing.T) {
	e := newEnv(t)
	e.exec(t, `INSERT INTO robots (conv_id, name, description, format, sign_secret_enc, ip_allowlist, created_by, created_at, updated_at, disabled_at, disabled_by_admin, deleted_at, last_pushed_at) VALUES
		(?, '告警机器人', '巡检脚本', 'wecom', 'x', '["10.10.2.15"]', ?, ?, ?, NULL, FALSE, NULL, ?), (?, '构建通知', '', 'native', NULL, '[]', ?, ?, ?, ?, TRUE, NULL, NULL),
		(?, '删掉的', '', 'native', NULL, '[]', ?, ?, ?, NULL, FALSE, ?, NULL), (?, '别的群的', '', 'native', NULL, '[]', ?, ?, ?, NULL, FALSE, NULL, NULL)`,
		alarm, wang, t0, t0, t0, alarm, wang, t0, t0, t0, alarm, wang, t0, t0, t0, gone, wang, t0, t0)
	for _, user := range []int64{wang, li} {
		var list protocol.RobotListResponse
		e.as(t, user, "GET", alarmRobots, "", 200, &list)
		if list.CanManage != (user == wang) || list.MaxRobots != 10 || list.BlockedReason != "" || len(list.Items) != 2 {
			t.Fatalf("%d 看到 %+v", user, list)
		}
		a, b := list.Items[0], list.Items[1]
		if a.ConvID != alarm || a.Name != "告警机器人" || a.Desc != "巡检脚本" || a.Format != "wecom" || !a.SignEnabled || a.Status != "active" || a.DisabledByAdmin ||
			a.CreatedBy != (protocol.UserRef{ID: wang, DisplayName: "王强"}) || !a.CreatedAt.Equal(t0) || a.LastPushedAt == nil || !a.LastPushedAt.Equal(t0) {
			t.Errorf("第一个 = %+v", a)
		}
		if b.SignEnabled || b.Status != "disabled" || !b.DisabledByAdmin || b.LastPushedAt != nil {
			t.Errorf("第二个 = %+v", b)
		}
		if user == li && a.IPAllowlist != nil || user == wang && (a.IPAllowlist == nil || !slices.Equal(*a.IPAllowlist, []string{"10.10.2.15"})) { // 只给群主和群管理员
			t.Errorf("%d 看到的 IP 白名单 = %v", user, a.IPAllowlist)
		}
	}
	for path, code := range map[string]string{"/convs/1032/robots": "not_found", "/convs/1033/robots": "not_found", "/convs/x/robots": "not_found"} {
		if got := e.as(t, wang, "GET", path, "", 404, nil); got != code {
			t.Errorf("%s = %s", path, got)
		}
	}
	if code := e.as(t, chen, "GET", alarmRobots, "", 403, nil); code != "not_member" {
		t.Errorf("不在群里 = %s", code)
	}
}

func TestRobotSettings(t *testing.T) {
	e := newEnv(t)
	settings := "/admin/robots/settings"
	var v protocol.RobotSettings
	if e.as(t, li, "GET", settings, "", 200, &v); !v.Enabled || v.Scope != "all" || v.DeptIDs == nil {
		t.Errorf("默认 = %+v", v)
	}
	for _, body := range []string{`{"enabled":true,"scope":"depts","dept_ids":[]}`, `{"enabled":true,"scope":"depts","dept_ids":[5]}`, `{"enabled":true,"scope":"x"}`} {
		if code := e.as(t, li, "PUT", settings, body, 400, nil); code != "invalid_request" {
			t.Errorf("%s = %s", body, code)
		}
	}
	reason := func() string {
		t.Helper()
		var list protocol.RobotListResponse
		e.as(t, wang, "GET", alarmRobots, "", 200, &list)
		return list.BlockedReason
	}
	// 群主王强的主部门是运维组（32），在信息技术部（3）下面；也在财务部（4），但不是主部门。
	for _, x := range []struct{ body, reason string }{
		{`{"enabled":true,"scope":"depts","dept_ids":[3,3]}`, ""}, {`{"enabled":true,"scope":"depts","dept_ids":[4]}`, "robot_dept_not_allowed"},
		{`{"enabled":false,"scope":"all","dept_ids":[4]}`, "feature_disabled"},
	} {
		e.as(t, li, "PUT", settings, x.body, 200, nil)
		if got := reason(); got != x.reason {
			t.Errorf("%s：%s，应为 %s", x.body, got, x.reason)
		}
	}
	n := len(e.audits)
	if l := e.audits[n-1]; n != 3 || l.Action != "open.robot.settings_update" || l.Role != "sysadmin" || l.Detail["changes"] == nil {
		t.Errorf("操作日志 = %+v", e.audits)
	}
	e.as(t, li, "PUT", settings, `{"enabled":true,"scope":"depts","dept_ids":[4]}`, 200, &v)
	if len(v.Depts) != 1 || v.Depts[0].Name != "财务部" {
		t.Errorf("设置 = %+v", v)
	}
	e.exec(t, "UPDATE conversations SET dept_id = 4 WHERE id = ?", alarm) // 部门群按对应的部门
	if got := reason(); got != "" {
		t.Errorf("部门群 = %s", got)
	}
	e.as(t, li, "PUT", settings, `{"enabled":true,"scope":"depts","dept_ids":[4]}`, 200, nil)
	if len(e.audits) != n+1 {
		t.Error("没有变化时不应写日志")
	}
}
