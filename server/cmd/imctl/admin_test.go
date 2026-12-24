package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"im/server/internal/admin"
	"im/server/internal/audit"
	"im/server/internal/auth"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/org"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

func TestAdminUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"x"}, {"create", "x"}, {"reset-password", "--password=x"}} {
		if err := adminCmd(context.Background(), args, os.Stdout); err == nil || !strings.Contains(err.Error(), "用法") {
			t.Errorf("%v：%v", args, err)
		}
	}
	f, err := os.Create(filepath.Join(t.TempDir(), "install.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = null.Close() }()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = r.Close(), w.Close() }()
	for _, out := range []*os.File{f, null, w} { // 空设备也是字符设备，但没有人看得到密码
		for _, sub := range []string{"create", "reset-password"} {
			if err := adminCmd(context.Background(), []string{sub}, out); err == nil || !strings.Contains(err.Error(), "终端") {
				t.Errorf("%s 输出到 %s：%v", sub, out.Name(), err)
			}
		}
	}
}

var shownPassword = regexp.MustCompile(`初始密码：(\S+)`)

// 从空库创建内置管理员到能用后台：首次登录必须先改密；重置后旧密码、旧令牌和设备证书都失效，锁定解除。
func TestBuiltinAdmin(t *testing.T) {
	ctx, conn := context.Background(), mysqltest.New(t)
	params := settings.New(conn)
	policy := auth.DefaultLoginSettings()
	policy.Password.ForceChangeAfterReset = false // 后台关掉“重置后须改密”也不影响内置管理员
	raw, _ := json.Marshal(policy)
	if _, err := conn.Exec("INSERT INTO settings (name, value, updated_by, updated_at) VALUES ('login', ?, 1, NOW(3))", raw); err != nil {
		t.Fatal(err)
	}
	svc := auth.New(auth.Config{Store: auth.NewMySQLStore(conn), Settings: params})
	run := func(create bool) (string, error) {
		t.Helper()
		var out bytes.Buffer
		if err := builtinAdmin(ctx, conn, audit.New(conn, nil), create, &out); err != nil {
			if out.Len() > 0 {
				t.Errorf("出错时还有输出：%s", out.String())
			}
			return "", err
		}
		m := shownPassword.FindStringSubmatch(out.String())
		if m == nil || !strings.Contains(out.String(), "登录账号：admin") {
			t.Fatalf("输出 = %s", out.String())
		}
		return m[1], nil
	}
	login := func(password string) (*auth.LoginResult, string) {
		t.Helper()
		res, err := svc.Login(ctx, protocol.AuthLoginRequest{Username: admin.BuiltinUsername, Password: password,
			Device: protocol.AuthLoginDevice{Platform: protocol.PlatformWindows}}, "127.0.0.1", "")
		var ae *auth.Error
		if errors.As(err, &ae) {
			return nil, ae.Body.Code
		}
		if err != nil {
			t.Fatal(err)
		}
		return res, ""
	}

	if _, err := run(false); err == nil || !strings.Contains(err.Error(), "admin create") {
		t.Errorf("还没创建就重置：%v", err)
	}
	first, err := run(true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run(true); err == nil || !strings.Contains(err.Error(), "已经有") {
		t.Errorf("再创建一次：%v", err)
	}
	if ok, err := (admin.Builtin{DB: conn}).Exists(ctx); !ok || err != nil {
		t.Errorf("Exists = %v, %v", ok, err)
	}
	snap, err := org.New(org.Config{Store: org.NewMySQLStore(conn), Settings: params}).Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}

	res, code := login(first)
	if code != "" || !res.MustChangePassword {
		t.Fatalf("用初始密码登录 = %+v %s", res, code)
	}
	if ids := snap.LiveDepts(); len(ids) != 1 {
		t.Errorf("新装的系统应建好最上级部门：%v", ids)
	}
	if u, ok := snap.User(res.User.ID); !ok || !u.Builtin || u.DisplayName != "系统管理员" {
		t.Errorf("组织数据里的内置管理员 = %+v %v", u, ok)
	}
	p, err := svc.Authenticate(ctx, res.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	const mine = "Own-Passw0rd"
	if err := svc.ChangePassword(ctx, p, protocol.AuthChangePasswordRequest{OldPassword: first, NewPassword: mine}, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if me, err := svc.Me(ctx, p); err != nil || len(me.Roles) != 1 || me.Roles[0].Role != protocol.AuthRoleSysadmin || me.MustChangePassword {
		t.Errorf("Me = %+v, %v", me, err)
	}
	if _, err := conn.Exec(`INSERT INTO device_certs (serial, user_id, device_id, public_key, issuer, not_before, not_after, created_at)
		VALUES ('01', ?, ?, 'k', REPEAT('i', 32), NOW(3), NOW(3) + INTERVAL 1 DAY, NOW(3))`, p.UserID, p.DeviceID); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO sso_sessions (id, token_hash, user_id, via, created_at, auth_at, expires_at, last_seen_at, apps)
		VALUES (REPEAT('a', 16), REPEAT('b', 32), ?, 'password', NOW(3), NOW(3), NOW(3) + INTERVAL 1 HOUR, NOW(3), '[]')`, p.UserID); err != nil {
		t.Fatal(err)
	}
	for range policy.Password.LockThreshold { // 输错到锁定
		login("wrong")
	}
	if _, code := login(mine); code != protocol.CodeAuthAccountLocked {
		t.Fatalf("锁定后登录 = %s", code)
	}

	second, err := run(false)
	if err != nil || second == first {
		t.Fatalf("重置 = %v，和上次相同：%v", err, second == first)
	}
	if _, err := svc.Authenticate(ctx, res.AccessToken); err == nil {
		t.Error("重置后旧令牌还能用")
	}
	var certs int
	if err := conn.QueryRow("SELECT COUNT(*) FROM device_certs WHERE revoked_at IS NOT NULL").Scan(&certs); err != nil || certs != 1 {
		t.Errorf("吊销了 %d 张证书，%v", certs, err)
	}
	if _, code := login(mine); code != protocol.CodeAuthWrongPassword {
		t.Errorf("重置后用旧密码登录 = %s", code)
	}
	if res, code := login(second); code != "" || !res.MustChangePassword {
		t.Errorf("重置后用新密码登录 = %+v %s", res, code)
	}

	rows, err := conn.Query("SELECT CONCAT_WS(' ', actor_role, action, target, target_label, summary, detail) FROM audit_log ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var logs []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(s, first) || strings.Contains(s, second) {
			t.Error("操作日志里有密码")
		}
		logs = append(logs, s)
	}
	object := fmt.Sprintf(" user:%d 系统管理员（admin） ", res.User.ID)
	if err := rows.Err(); err != nil || len(logs) != 3 || !strings.HasPrefix(logs[0], "ops ops.admin_create"+object) || !strings.Contains(logs[0], "os_user") ||
		!strings.Contains(logs[0], "root_dept_id") || !strings.HasPrefix(logs[1], "system sso.logout"+object) || !strings.HasPrefix(logs[2], "ops ops.admin_reset_password"+object) || !strings.Contains(logs[2], `"revoked_devices":1`) {
		t.Errorf("操作日志 = %q，%v", logs, err)
	}
}

// 工号 admin（不区分大小写）已经给了别人时，既不创建也不重置，免得把普通账号变成管理员。
func TestBuiltinAdminTaken(t *testing.T) {
	conn := mysqltest.New(t)
	if _, err := conn.Exec(`INSERT INTO users (username, employee_no, display_name, password_hash, source, created_at, updated_at)
		VALUES ('Admin', 'Admin', '张伟', 'x', 'manual', NOW(3), NOW(3))`); err != nil {
		t.Fatal(err)
	}
	for _, create := range []bool{true, false} {
		if err := builtinAdmin(context.Background(), conn, audit.New(conn, nil), create, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "Admin") {
			t.Errorf("create=%v：%v", create, err)
		}
	}
	var n int
	if err := conn.QueryRow("SELECT (SELECT COUNT(*) FROM users WHERE password_hash <> 'x') + (SELECT COUNT(*) FROM user_roles) + (SELECT COUNT(*) FROM audit_log)").Scan(&n); err != nil || n != 0 {
		t.Errorf("改了 %d 处，%v", n, err)
	}
}

// 完整走一遍命令：读环境变量、检查迁移、显示密码。测试里没有终端，用文件代替。
func TestAdminCommand(t *testing.T) {
	conn, dsn := mysqltest.NewDSN(t)
	t.Setenv("IM_MYSQL_DSN", dsn)
	out, err := os.Create(filepath.Join(t.TempDir(), "tty"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = out.Close() }()
	terminal = func(f *os.File) bool { return f == out }
	defer func() { terminal = isTerminal }()
	for _, sub := range []string{"create", "reset-password"} {
		if err := adminCmd(context.Background(), []string{sub}, out); err != nil {
			t.Errorf("%s：%v", sub, err)
		}
	}
	if ok, err := (admin.Builtin{DB: conn}).Exists(context.Background()); !ok || err != nil {
		t.Errorf("Exists = %v, %v", ok, err)
	}
}
