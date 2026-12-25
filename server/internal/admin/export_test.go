package admin

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"im/server/internal/protocol"
)

func TestExportUsers(t *testing.T) {
	e := newEnv(t)
	type req = protocol.AdminUserExportRequest
	e.exec(t, "UPDATE users SET email = 'zw@example.invalid', joined_on = '2020-03-04', last_login_at = NULL, source = 'import' WHERE id = ?", zhang)
	export := func(user int64, r req) (string, []string) {
		t.Helper()
		name, rows := e.download(t, user, "POST", "/users/export", r, "人员")
		if len(rows) > 0 {
			if rows[0] != "姓名|工号|手机号|邮箱|入职日期|部门|职务|账号来源|状态|最近登录" {
				t.Errorf("表头 = %s", rows[0])
			}
			rows = rows[1:]
		}
		return name, rows
	}
	name, rows := export(root, req{DeptID: 4})
	last := t0.Local().Format("2006-01-02 15:04")
	if want := []string{"张伟|T0017|13700000017|zw@example.invalid|2020-03-04|信息技术部、财务部|职员|Excel 导入|待激活|",
		"钱敏|T0030|13700000030|||财务部、运维组|职员|后台新建|正常|" + last, "陈静|T0035|13700000035|||财务部|职员|后台新建|已禁用|" + last,
		"刘洋|T0041|13700000041|||财务部|职员|后台新建|正常|" + last}; name != "人员-"+t0.Local().Format("20060102")+".xlsx" || !slices.Equal(rows, want) {
		t.Errorf("%s\n%s，应为\n%s", name, strings.Join(rows, "\n"), strings.Join(want, "\n"))
	}
	if a := e.audits; len(a) != 1 || a[0].Action != "admin.user.export" || fmt.Sprint(a[0].Detail) != "map[count:4 dept_id:4]" {
		t.Errorf("日志 = %+v", a)
	}
	// 部门管理员只导出管理范围内的人，选了范围外的人也略过。
	if _, rows = export(li, req{}); len(rows) != 5 {
		t.Errorf("部门管理员导出 %q", rows)
	}
	e.audits = nil
	if _, rows = export(li, req{UserIDs: []int64{wang, liu}, State: "x"}); len(rows) != 1 || !strings.HasPrefix(rows[0], "王强|") {
		t.Errorf("选了范围外的人 = %q", rows)
	}
	if d := fmt.Sprint(e.audits[0].Detail); d != "map[count:1 user_ids:[9 41]]" {
		t.Errorf("日志 = %s", d)
	}
	if s, _ := export(root, req{State: "x"}); s != `400 invalid_request {"fields":{"state":"invalid"}}` {
		t.Errorf("条件不对 = %s", s)
	}
}

func TestImportTemplate(t *testing.T) {
	e := newEnv(t)
	name, rows := e.download(t, root, "GET", "/import/template", nil, "人员")
	if name != "人员导入模板.xlsx" || len(rows) != 2 || rows[0] != "姓名|工号|手机号|部门|职务|邮箱|入职日期|办公室" || !strings.HasPrefix(rows[1], "示例") {
		t.Errorf("模板 = %s %q", name, rows)
	}
	if _, rows = e.download(t, root, "GET", "/import/template", nil, "部门"); len(rows) != 2 || rows[0] != "部门路径|部门编号" {
		t.Errorf("部门表 = %q", rows)
	}
}

func TestExportTooMany(t *testing.T) {
	e := newEnv(t)
	for i := range 10 { // 每次写 500 行
		values := strings.TrimSuffix(strings.Repeat("(?, ?, '甲', 'x', 'manual', NOW(3), NOW(3)),", 500), ",")
		var args []any
		for j := range 500 {
			id := 1000 + i*500 + j
			args = append(args, id, fmt.Sprint("M", id))
		}
		e.exec(t, "INSERT INTO users (id, username, display_name, password_hash, source, created_at, updated_at) VALUES "+values, args...)
	}
	s, _ := e.download(t, root, "POST", "/users/export", nil, "")
	want(t, "超过 5000 人", s, `400 invalid_request {"max_rows":5000}`)
}
