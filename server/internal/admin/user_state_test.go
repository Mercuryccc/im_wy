package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"im/server/internal/auth"
	"im/server/internal/protocol"
	"im/server/internal/settings"
	"im/server/internal/sso"
)

// setPassword 给人员设一个能登录的密码。
func (e *env) setPassword(t *testing.T, user int64, password string) {
	t.Helper()
	hash, err := e.auth.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	e.exec(t, "UPDATE users SET password_hash = ? WHERE id = ?", hash, user)
}

// group 建一个群，第一个人是群主。
func (e *env) group(t *testing.T, users ...int64) int64 {
	t.Helper()
	id := e.exec(t, "INSERT INTO conversations (type, name, owner_id, created_at, updated_at) VALUES ('group', '群', ?, ?, ?)", users[0], t0, t0)
	for i, u := range users {
		role := protocol.ConvRoleMember
		if i == 0 {
			role = protocol.ConvRoleOwner
		}
		e.exec(t, "INSERT INTO conversation_members (conv_id, user_id, role, status, joined_at, joined_seq) VALUES (?, ?, ?, 'active', ?, ?)", id, u, role, t0, i)
	}
	return id
}

func TestDisableUser(t *testing.T) {
	e := newEnv(t)
	e.setPassword(t, li, "Passw0rd")
	want(t, "先登录", e.login(t, "T0021", "Passw0rd"), "ok")
	a, solo := e.group(t, li, wang, zhang), e.group(t, li, chen)
	e.exec(t, "UPDATE conversation_members SET role = 'admin' WHERE conv_id = ? AND user_id = ?", a, zhang)
	device := e.row(t, "SELECT id FROM devices WHERE user_id = ?", li)

	path := fmt.Sprint("/users/", li, "/disable")
	want(t, "原因太长", e.call(t, root, "POST", path, protocol.AdminUserDisableRequest{Reason: fmt.Sprintf("%033d", 0)}, nil),
		`400 invalid_request {"fields":{"reason":"too_long"}}`)
	e.logs()
	var resp protocol.AdminUserDisableResponse
	want(t, "禁用", e.call(t, root, "POST", path, protocol.AdminUserDisableRequest{Reason: " 离职 "}, &resp), "200")
	if u := resp.User; u.State != "disabled" || u.DisabledReason != "离职" || !u.DisabledAt.Equal(t0) || len(u.Roles) != 0 ||
		resp.TransferredGroups != 1 || resp.UntransferredGroups != 1 {
		t.Errorf("响应 = %+v", resp)
	}
	var details []string
	for _, a := range e.audits {
		raw, _ := json.Marshal(a.Detail)
		details = append(details, a.Action+" "+string(raw))
	}
	if s := []string{`admin.user.disable {"reason":"离职","revoked_devices":1,"revoked_roles":[{"role":"dept_admin","dept":{"id":3,"name":"信息技术部"}}]}`,
		fmt.Sprintf(`admin.user.disable_cleanup {"removed_shares":0,"transferred":[{"conv_id":%d,"new_owner_id":%d}],"untransferred":[%d]}`, a, zhang, solo)}; !slices.Equal(details, s) {
		t.Errorf("日志 = %q，应为 %q", details, s)
	}
	if !slices.Equal(e.kicks, []string{device + " account_disabled"}) || !slices.Equal(e.spaces, []string{fmt.Sprint("disabled ", li)}) || e.orgN != 1 {
		t.Errorf("踢下线 %v，文件库 %v，推送 %d 次", e.kicks, e.spaces, e.orgN)
	}
	want(t, "禁用后登录", e.login(t, "T0021", "Passw0rd"), "account_disabled")
	want(t, "再禁用一次", e.call(t, root, "POST", path, nil, nil), "409 conflict")

	// 恢复：密码不变，管理角色和群主不恢复。
	e.logs()
	var u protocol.AdminUser
	want(t, "恢复", e.call(t, root, "POST", fmt.Sprint("/users/", li, "/enable"), nil, &u), "200")
	if u.State != "active" || u.DisabledReason != "" || u.DisabledAt != nil || len(u.Roles) != 0 {
		t.Errorf("恢复后 = %+v", u)
	}
	e.wantLogs(t, "恢复", fmt.Sprint("admin.user.enable user:", li))
	want(t, "恢复后登录", e.login(t, "T0021", "Passw0rd"), "ok")
	want(t, "再恢复一次", e.call(t, root, "POST", fmt.Sprint("/users/", li, "/enable"), nil, nil), "409 conflict")
	if got := e.row(t, "SELECT owner_id FROM conversations WHERE id = ?", a); got != fmt.Sprint(zhang) {
		t.Errorf("群主 = %s", got)
	}
}

// 停用时结束单点登录会话，照样通知他登录过的接入系统。
func TestDisableUserSSO(t *testing.T) {
	e := newEnv(t)
	e.store.SetSSO(sso.NewSessions(settings.New(e.conn), e))
	app := e.exec(t, `INSERT INTO apps (app_id, name, description, scopes, visible_scope, group_ids, ip_allowlist, redirect_uris, sso_protocol, logout_url, status, secret_enc, secret_last4, created_by, created_at, updated_at)
		VALUES ('oa', '测试系统', '', '["sso:login"]', '{"all":true}', '[]', '[]', '[]', 'oidc', 'https://oa.example.local/logout', 'active', '', '', ?, ?, ?)`, root, t0, t0)
	e.exec(t, `INSERT INTO sso_sessions (id, token_hash, user_id, via, created_at, auth_at, expires_at, last_seen_at, apps)
		VALUES (REPEAT('a', 16), REPEAT('b', 32), ?, 'password', ?, ?, ?, ?, JSON_ARRAY(JSON_OBJECT('app_id', ?)))`, li, t0, t0, t0.Add(time.Hour), t0, app)
	want(t, "禁用", e.call(t, root, "POST", fmt.Sprint("/users/", li, "/disable"), nil, nil), "200")
	if got := e.row(t, "SELECT GROUP_CONCAT(kind) FROM outbox"); got != sso.NoticeKind(app).Name {
		t.Errorf("退出通知 = %s", got)
	}
	i := slices.IndexFunc(e.audits, func(a auth.AuditEntry) bool { return a.Action == "sso.logout" })
	if i < 0 || e.audits[i].Detail["reason"] != "account_disabled" || e.audits[i].Role != "system" || e.row(t, "SELECT revoked_at IS NOT NULL FROM sso_sessions") != "1" {
		t.Errorf("操作日志 = %+v", e.audits)
	}
}

func TestDisableUserRules(t *testing.T) {
	e := newEnv(t)
	e.exec(t, `INSERT INTO users (id, username, display_name, password_hash, status, source, created_at, updated_at)
		VALUES (1, 'admin', '系统管理员', 'x', 'active', 'builtin', ?, ?)`, t0, t0)
	e.exec(t, "INSERT INTO user_departments (user_id, dept_id, title, is_primary, sort) VALUES (?, 32, '', FALSE, 1)", chen)
	for _, c := range []struct {
		name string
		user int64
		path string
		want string
	}{
		{"内置管理员", root, "/users/1/disable", "403 builtin_account"},
		{"自己", root, fmt.Sprint("/users/", root, "/disable"), "409 self_operation"},
		{"不存在", root, "/users/99/disable", "404 not_found"},
		{"部门管理员禁用系统管理员", li, fmt.Sprint("/users/", root, "/disable"), "403 forbidden"},
		{"部门管理员禁用主部门在范围外的人", li, fmt.Sprint("/users/", qian, "/disable"), "403 forbidden"},
		{"部门管理员恢复主部门在范围外的人", li, fmt.Sprint("/users/", chen, "/enable"), "403 forbidden"},
		{"部门管理员禁用范围外的人", li, fmt.Sprint("/users/", liu, "/disable"), "404 not_found"},
		{"部门管理员恢复范围外的人", li, fmt.Sprint("/users/", liu, "/enable"), "404 not_found"},
		{"部门管理员禁用自己", li, fmt.Sprint("/users/", li, "/disable"), "409 self_operation"},
		{"部门管理员禁用范围内的人", li, fmt.Sprint("/users/", wang, "/disable"), "200"},
		{"部门管理员恢复范围内的人", li, fmt.Sprint("/users/", wang, "/enable"), "200"},
		{"系统管理员禁用另一个系统管理员", root, fmt.Sprint("/users/", boss, "/disable"), "200"},
	} {
		want(t, c.name, e.call(t, c.user, "POST", c.path, nil, nil), c.want)
	}
	// 只剩一名账号正常的系统管理员时不能禁用。
	e.exec(t, "UPDATE users SET status = 'active' WHERE id = ?", boss)
	e.exec(t, "INSERT INTO user_roles (user_id, role, dept_id, created_at) VALUES (?, 'sysadmin', 0, ?)", boss, t0)
	want(t, "还有别的系统管理员", e.call(t, boss, "POST", fmt.Sprint("/users/", root, "/disable"), nil, nil), "200")
	want(t, "最后一名系统管理员", e.call(t, boss, "POST", fmt.Sprint("/users/", boss, "/disable"), nil, nil), "409 last_sysadmin")
	// 调部门的人收到涉及的部门空间的变化，含各级上级。
	e.spaces = nil
	want(t, "调部门", e.call(t, boss, "PATCH", fmt.Sprint("/users/", wang),
		protocol.AdminUserUpdateRequest{Depts: &[]protocol.OrgMembership{mem(4, "会计", true, 1)}}, nil), "200")
	if !slices.Equal(e.spaces, []string{"[1 3 4 32] [9]"}) {
		t.Errorf("文件库通知 = %v", e.spaces)
	}
}

// 停用提交以后请求中断（管理员关了页面）：转让群主照样做完。
func TestDisableUserInterrupted(t *testing.T) {
	e := newEnv(t)
	e.setPassword(t, li, "Passw0rd")
	want(t, "先登录", e.login(t, "T0021", "Passw0rd"), "ok") // 有终端可踢
	g := e.group(t, li, wang)
	ctx, cancel := context.WithCancel(t.Context())
	e.logs()
	e.onKick = func() { // 这时还没有转让群主，禁用的日志已经写了
		cancel()
		e.wantLogs(t, "踢下线时", fmt.Sprint("admin.user.disable user:", li))
	}
	resp, err := e.svc.DisableUser(ctx, &Actor{UserID: root}, li, "")
	if err != nil || ctx.Err() == nil || resp.TransferredGroups != 1 || resp.Incomplete {
		t.Fatalf("响应 = %+v，%v", resp, err)
	}
	if got := e.row(t, "SELECT owner_id FROM conversations WHERE id = ?", g); got != fmt.Sprint(wang) {
		t.Errorf("群主 = %s", got)
	}
	e.wantLogs(t, "停用", fmt.Sprint("admin.user.disable_cleanup user:", li))
}

// 群被别的事务一直占着，转让群主到了时限：账号已经禁用，照样返回结果并标明没有做完；批量时也一样。
func TestDisableUserTimeout(t *testing.T) {
	e := newEnv(t)
	e.svc.cleanup = 300 * time.Millisecond
	groups := []int64{e.group(t, wang, zhang), e.group(t, zhang, wang)}
	tx, err := e.conn.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec("UPDATE conversations SET name = '占用' WHERE id IN (?, ?)", groups[0], groups[1]); err != nil {
		t.Fatal(err)
	}
	e.logs()
	var resp protocol.AdminUserDisableResponse
	want(t, "禁用", e.call(t, root, "POST", fmt.Sprint("/users/", wang, "/disable"), nil, &resp), "200")
	if !resp.Incomplete || resp.User.State != "disabled" || resp.TransferredGroups != 0 {
		t.Errorf("响应 = %+v", resp)
	}
	e.wantLogs(t, "禁用", fmt.Sprint("admin.user.disable user:", wang), fmt.Sprint("admin.user.disable_cleanup user:", wang))
	var batch protocol.AdminUserBatchResponse
	want(t, "批量禁用", e.call(t, root, "POST", "/users/batch", protocol.AdminUserBatchRequest{Action: "disable", UserIDs: []int64{zhang, qian}}, &batch), "200")
	if r := batch.Items; !r[0].OK || !r[0].Incomplete || !r[1].OK || r[1].Incomplete {
		t.Errorf("批量 = %+v", r)
	}
}

// 停用后的处理没有做完时标明，再禁用一次接着做；都做完了才返回 409。
func TestDisableUserAgain(t *testing.T) {
	e := newEnv(t)
	path := fmt.Sprint("/users/", wang, "/disable")
	var resp protocol.AdminUserDisableResponse
	e.shareErr = errors.New("数据库断开")
	want(t, "删除共享出错", e.call(t, root, "POST", path, protocol.AdminUserDisableRequest{Reason: "离职"}, &resp), "200")
	if !resp.Incomplete || resp.User.State != "disabled" {
		t.Errorf("响应 = %+v", resp)
	}
	e.shareErr, e.shares = nil, 2
	g := e.group(t, wang, zhang) // 停用时没转让成的群
	e.logs()
	resp = protocol.AdminUserDisableResponse{}
	want(t, "再禁用一次，接着做", e.call(t, root, "POST", path, protocol.AdminUserDisableRequest{Reason: "别的原因"}, &resp), "200")
	if resp.Incomplete || resp.TransferredGroups != 1 || resp.User.DisabledReason != "离职" {
		t.Errorf("响应 = %+v", resp)
	}
	if a := e.audits[0]; len(e.audits) != 1 || a.Action != "admin.user.disable_cleanup" || a.Summary != "禁用账号 王强（T0009）后转让群主 1 个群，删除文件夹共享 2 个" || a.Detail["incomplete"] != nil {
		t.Errorf("日志 = %+v", e.audits)
	}
	if got := e.row(t, "SELECT owner_id FROM conversations WHERE id = ?", g); got != fmt.Sprint(zhang) {
		t.Errorf("群主 = %s", got)
	}
	e.shares = 0
	want(t, "都做完了", e.call(t, root, "POST", path, nil, nil), "409 conflict")

	e.connect(wang, "dv_w1") // 长连接没有断开成
	e.connect(li, "dv_l1")
	e.logs()
	e.kicks = nil
	want(t, "还有连着的终端", e.call(t, root, "POST", path, nil, nil), "200")
	if !slices.Equal(e.kicks, []string{"dv_w1 account_disabled"}) || !e.Online("dv_l1") {
		t.Errorf("踢下线 = %q", e.kicks)
	}
	if a := e.audits; len(a) != 1 || a[0].Summary != "禁用账号 王强（T0009）后转让群主 0 个群，删除文件夹共享 0 个，断开还连着的终端 1 个" || a[0].Detail["kicked_devices"] != 1 {
		t.Errorf("日志 = %+v", a)
	}
	want(t, "断开以后", e.call(t, root, "POST", path, nil, nil), "409 conflict")
}
