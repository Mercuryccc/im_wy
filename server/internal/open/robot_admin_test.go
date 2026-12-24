package open

import (
	"fmt"
	"testing"
	"time"

	"im/server/internal/protocol"
)

const adminRobots = "/admin/robots"

func TestRobotAdmin(t *testing.T) {
	e := newEnv(t)
	today, yesterday := day(e.now).Time, day(e.now.Add(-24*time.Hour)).Time
	e.exec(t, `INSERT INTO robots (id, conv_id, name, format, ip_allowlist, created_by, created_at, updated_at, disabled_at, deleted_at, pushed_day, pushed_count) VALUES
		(1, ?, '告警机器人', 'wecom', '["10.10.2.15"]', ?, ?, ?, NULL, NULL, ?, 14), (2, ?, '构建通知', 'native', '[]', ?, ?, ?, ?, NULL, ?, 9),
		(3, ?, '删掉的', 'native', '[]', ?, ?, ?, NULL, ?, NULL, 0), (4, ?, '解散的群里的', 'native', '[]', ?, ?, ?, NULL, NULL, NULL, 0)`,
		alarm, wang, t0, t0, today, alarm, wang, t0, t0, t0, yesterday, alarm, wang, t0, t0, t0, gone, wang, t0, t0)
	list := func(query string) (ids []int64, resp protocol.RobotAdminListResponse) {
		t.Helper()
		e.as(t, li, "GET", adminRobots+query, "", 200, &resp)
		for _, x := range resp.Items {
			ids = append(ids, x.Robot.ID)
		}
		return ids, resp
	}
	ids, resp := list("")
	if fmt.Sprint(ids) != "[2 1]" || resp.NextCursor != "" {
		t.Fatalf("列表 = %v", ids)
	}
	if a, b := resp.Items[1], resp.Items[0]; a.TodayCount != 14 || b.TodayCount != 0 || a.Conv != (protocol.OpenGroupRef{ID: alarm, Name: "监控告警群"}) || a.Robot.IPAllowlist == nil || len(*a.Robot.IPAllowlist) != 1 {
		t.Errorf("列表 = %+v", resp.Items)
	}
	for query, want := range map[string]string{"?status=active": "[1]", "?status=disabled": "[2]", "?conv_id=1031": "[2 1]", "?conv_id=1033": "[]", "?limit=1": "[2]"} {
		if ids, _ := list(query); fmt.Sprint(ids) != want {
			t.Errorf("%s = %v，应为 %s", query, ids, want)
		}
	}
	_, resp = list("?limit=1")
	if ids, resp := list("?limit=1&cursor=" + resp.NextCursor); fmt.Sprint(ids) != "[1]" || resp.NextCursor != "" {
		t.Errorf("第二页 = %v %q", ids, resp.NextCursor)
	}
	for _, query := range []string{"?status=deleted", "?limit=201", "?limit=-1", "?cursor=x", "?conv_id=x"} {
		if code := e.as(t, li, "GET", adminRobots+query, "", 400, nil); code != "invalid_request" {
			t.Errorf("%s = %s", query, code)
		}
	}

	var r protocol.Robot
	off, on := adminRobots+"/2/disable", adminRobots+"/2/enable"
	if e.as(t, li, "POST", off, "", 200, &r); r.Status != "disabled" || !r.DisabledByAdmin { // 群里自己停用的，再由系统管理员停用
		t.Errorf("停用 = %+v", r)
	}
	if l := e.audits[len(e.audits)-1]; l.Action != "open.robot.disable" || l.Role != "sysadmin" || l.Detail["by_admin"] != true || l.Detail["conv_name"] != "监控告警群" {
		t.Errorf("操作日志 = %+v", l)
	}
	if code := e.as(t, wang, "POST", alarmRobots+"/2/enable", "", 403, nil); code != "robot_disabled_by_admin" {
		t.Errorf("群主启用 = %s", code)
	}
	n := len(e.audits)
	e.as(t, li, "POST", off, "", 200, nil)
	if e.as(t, li, "POST", on, "", 200, &r); r.Status != "active" || r.DisabledByAdmin {
		t.Errorf("恢复 = %+v", r)
	}
	e.as(t, li, "POST", on, "", 200, nil)
	if len(e.audits) != n+1 {
		t.Errorf("重复停用、恢复不应写日志，写了 %d 条", len(e.audits)-n)
	}
	for _, id := range []string{"3", "4", "99", "x", "0"} {
		if code := e.as(t, li, "POST", adminRobots+"/"+id+"/disable", "", 404, nil); code != "not_found" {
			t.Errorf("停用 %s = %s", id, code)
		}
	}
}

func TestRobotLookup(t *testing.T) {
	e := newEnv(t)
	e.exec(t, `INSERT INTO robots (id, conv_id, name, description, format, ip_allowlist, created_by, created_at, updated_at, disabled_at, deleted_at) VALUES
		(1, ?, '告警机器人', '巡检脚本', 'wecom', '["10.10.2.15"]', ?, ?, ?, NULL, NULL), (2, ?, '构建通知', '', 'native', '[]', ?, ?, ?, ?, NULL),
		(3, ?, '删掉的', '', 'native', '[]', ?, ?, ?, ?, ?), (4, 999, '别的群的', '', 'native', '[]', ?, ?, ?, NULL, NULL)`,
		alarm, wang, t0, t0, alarm, wang, t0, t0, t0, alarm, wang, t0, t0, t0, t0, wang, t0, t0)
	get := func(user int64) []protocol.RobotProfile {
		t.Helper()
		var resp protocol.OpenLookupResponse
		e.as(t, user, "GET", "/apps/lookup?robot_ids=3&robot_ids=1&robot_ids=4&robot_ids=2&robot_ids=99", "", 200, &resp)
		return resp.Robots
	}
	want := []protocol.RobotProfile{{ID: 3, ConvID: alarm, Name: "删掉的", Format: "native", Status: "deleted"}, // 按传入的顺序
		{ID: 1, ConvID: alarm, Name: "告警机器人", Desc: "巡检脚本", Format: "wecom", Status: "active"}, {ID: 2, ConvID: alarm, Name: "构建通知", Format: "native", Status: "disabled"}}
	if got := get(li); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("群成员 = %+v", got)
	}
	e.exec(t, "UPDATE conversation_members SET status = 'removed' WHERE conv_id = ? AND user_id = ?", alarm, li)
	if got := get(li); len(got) != 3 {
		t.Errorf("退出群以后 = %+v", got)
	}
	if names, err := e.svc.RobotNames(t.Context(), []int64{1, 3, 99}); err != nil || len(names) != 2 || names[1] != "告警机器人" || names[3] != "删掉的" {
		t.Errorf("名称 = %v %v", names, err)
	}
	if got := get(chen); got == nil || len(got) != 0 {
		t.Errorf("没在群里待过 = %+v", got)
	}
}
