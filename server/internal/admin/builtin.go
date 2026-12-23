package admin

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/org"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

// BuiltinUsername 是系统内置管理员的登录账号。
const BuiltinUsername = "admin"

const builtinName = "系统管理员"

// Builtin 创建系统内置管理员、重置它的密码（docs/api/http/auth.md「内置管理员」）。只给服务器上的 imctl 用，没有接口。
// 返回的初始密码只在这里出现一次，调用方只能显示给操作的人，不能写进日志。
type Builtin struct {
	DB       *sql.DB
	Accounts Accounts
	Now      func() time.Time // 不设时用当前时间
}

// Exists 报告有没有系统内置管理员。
func (b Builtin) Exists(ctx context.Context) (bool, error) {
	u, err := db.New(b.DB).GetUserByUsername(ctx, BuiltinUsername)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && u.Source == protocol.AdminSourceBuiltin, err
}

// Create 创建内置管理员：没有工号和部门，带系统管理员角色，首次登录必须改密。已经有 admin 账号时报错，什么也不改。
func (b Builtin) Create(ctx context.Context) (password string, err error) {
	var hash string
	if password, err = b.password(ctx, &hash); err != nil {
		return "", err
	}
	err = b.inTx(ctx, func(q *db.Queries, now time.Time) error {
		if err := q.LockOrgState(ctx); err != nil { // 和后台新建人员依次进行
			return err
		}
		u, err := q.GetUserByUsername(ctx, BuiltinUsername)
		switch {
		case err == nil && u.Source == protocol.AdminSourceBuiltin:
			return errors.New("已经有系统内置管理员，不能再创建；忘记密码时执行 imctl admin reset-password")
		case err == nil:
			return errNotBuiltin(u.Username)
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		seq, err := q.NextOrgSeq(ctx)
		if err != nil {
			return err
		}
		pinyin, _ := org.Pinyin(builtinName)
		id, err := q.InsertAdminUser(ctx, db.InsertAdminUserParams{Username: BuiltinUsername, DisplayName: builtinName, Pinyin: pinyin,
			PasswordHash: hash, Source: protocol.AdminSourceBuiltin, MustChangePassword: true, OrgSeq: seq, CreatedAt: now, UpdatedAt: now})
		if err != nil {
			return err
		}
		return q.InsertUserRole(ctx, db.InsertUserRoleParams{UserID: id, Role: protocol.AuthRoleSysadmin, CreatedAt: now})
	})
	if err != nil {
		return "", err
	}
	return password, nil
}

// ResetPassword 换成新的随机初始密码并解除锁定，登录后必须改密；同时吊销它全部终端的令牌和设备证书，返回下线了几个终端。
// 在线的终端由 im-server 断开（auth.Service 的 WatchRevoked）。
func (b Builtin) ResetPassword(ctx context.Context) (password string, devices int, err error) {
	var hash string
	if password, err = b.password(ctx, &hash); err != nil {
		return "", 0, err
	}
	err = b.inTx(ctx, func(q *db.Queries, now time.Time) error {
		u, err := q.GetUserByUsername(ctx, BuiltinUsername)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return errors.New("还没有系统内置管理员，请先执行 imctl admin create")
		case err != nil:
			return err
		case u.Source != protocol.AdminSourceBuiltin:
			return errNotBuiltin(u.Username)
		}
		if err := q.SetUserPassword(ctx, db.SetUserPasswordParams{PasswordHash: hash, MustChangePassword: true, UpdatedAt: now, ID: u.ID}); err != nil {
			return err
		}
		out, err := b.Accounts.ForceLogout(ctx, q, u.ID, "", protocol.WSKickAdmin)
		if err != nil {
			return err
		}
		devices = len(out.Devices)
		return nil
	})
	if err != nil {
		return "", 0, err
	}
	return password, devices, nil
}

func errNotBuiltin(username string) error {
	return fmt.Errorf("账号 %s 已存在，但不是系统内置管理员，请先在后台把这个人的工号改掉", username)
}

// password 按现在的密码规则生成初始密码并算出哈希。
func (b Builtin) password(ctx context.Context, hash *string) (string, error) {
	st, err := settings.New(b.DB).LoginSettings(ctx)
	if err != nil {
		return "", err
	}
	password := auth.InitialPassword(st.Password)
	*hash, err = b.Accounts.HashPassword(password)
	return password, err
}

func (b Builtin) inTx(ctx context.Context, fn func(q *db.Queries, now time.Time) error) error {
	now := time.Now
	if b.Now != nil {
		now = b.Now
	}
	tx, err := b.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开始事务：%w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(db.New(tx), now().UTC().Truncate(time.Millisecond)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交事务：%w", err)
	}
	return nil
}
