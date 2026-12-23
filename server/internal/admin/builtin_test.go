package admin

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"im/server/internal/protocol"
)

// 新装的系统：创建内置管理员时一起建好最上级部门，之后才能建部门、导入；抢先用 admin 提交的注册申请作废。
func TestBuiltinCreateOnEmptySystem(t *testing.T) {
	e := newEnv(t)
	for _, table := range []string{"user_departments", "user_roles", "departments"} {
		e.exec(t, "DELETE FROM "+table)
	}
	e.exec(t, "DELETE FROM users")
	users := []string{"冯宇|IT0101|13700000101|信息技术部|工程师||"}
	d, err := parseImport(importFile(users, []string{"信息技术部|IT"}))
	if err != nil {
		t.Fatal(err)
	}
	snap, err := e.org.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var fe *Error
	if _, err := d.check(t.Context(), e.svc.q, snap); !errors.As(err, &fe) || !strings.Contains(fe.Body.Msg, "imctl admin create") {
		t.Errorf("没有最上级部门时导入：%v", err)
	}
	for i, status := range []string{"pending", "rejected"} { // 工号不分大小写只能有一条，轮流放
		e.exec(t, `INSERT INTO registrations (username, display_name, phone, dept_id, password_hash, status, submitted_at)
			VALUES (?, '某人', '13700000199', 1, 'x', ?, ?)`, []string{"Admin", "admin2"}[i], status, t0)
	}

	b := Builtin{DB: e.conn, Accounts: e.auth}
	res, err := b.Create(context.Background())
	if err != nil || res.UserID == 0 || res.RootDept == 0 || res.Voided != 1 || res.Password == "" {
		t.Fatalf("Create = %+v, %v", res, err)
	}
	if s := e.row(t, "SELECT CONCAT_WS(' ', COUNT(*), MAX(username)) FROM registrations"); s != "1 admin2" {
		t.Errorf("剩下的注册申请 = %s", s)
	}
	if s := e.row(t, fmt.Sprintf("SELECT CONCAT_WS(' ', name, parent_id IS NULL, path = '/%d/', source, org_seq > 0) FROM departments", res.RootDept)); s != "本单位 1 1 manual 1" {
		t.Errorf("最上级部门 = %s", s)
	}

	var dept protocol.AdminDept
	if s := e.call(t, res.UserID, "POST", "/depts", protocol.AdminDeptCreateRequest{Name: "财务部", ParentID: res.RootDept}, &dept); s != "201" {
		t.Errorf("建下级部门 = %s", s)
	}
	if s := e.call(t, res.UserID, "PATCH", fmt.Sprintf("/depts/%d", res.RootDept), map[string]any{"name": "某单位"}, nil); s != "200" {
		t.Errorf("给最上级部门改名 = %s", s)
	}
	if p := e.plan(t, users, []string{"信息技术部|IT"}); len(p.issues) != 0 || len(p.users) != 1 || len(p.depts) != 1 {
		t.Errorf("有了最上级部门再校验 = %+v", p)
	}
}

// 已经有部门的系统（例如用 SQL 准备的）不再建最上级部门。
func TestBuiltinCreateWithDepts(t *testing.T) {
	e := newEnv(t)
	if res, err := (Builtin{DB: e.conn, Accounts: e.auth}).Create(context.Background()); err != nil || res.RootDept != 0 || res.Voided != 0 {
		t.Errorf("Create = %+v, %v", res, err)
	}
	if s := e.row(t, "SELECT COUNT(*) FROM departments"); s != "4" {
		t.Errorf("部门数 = %s", s)
	}
}
