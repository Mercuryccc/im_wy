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

// BuiltinLabel 是操作日志里内置管理员的对象说明，写法同后台对其他人的操作（userLabel）。
const BuiltinLabel = builtinName + "（" + BuiltinUsername + "）"

// rootDeptName 是新装系统的最上级部门；以后可以在后台改名。
const rootDeptName = "本单位"

// Builtin 创建系统内置管理员、重置它的密码（docs/api/http/auth.md「内置管理员」）。只给服务器上的 imctl 用，没有接口。
// 返回的初始密码只在这里出现一次，调用方只能显示给操作的人，不能写进日志。
type Builtin struct {
	DB       *sql.DB
	Accounts Accounts
	Now      func() time.Time // 不设时用当前时间
}

// BuiltinResult 是创建内置管理员或重置它的密码的结果。
type BuiltinResult struct {
	UserID   int64
	Password string // 初始密码
	Devices  int    // 重置时下线了几个终端
	RootDept int64  // 创建时系统里还没有部门，一起建的最上级部门；没有建时为 0
	Voided   int64  // 创建时作废了几条工号 admin 的注册申请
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
// 新装的系统还没有部门，后台建部门、建人员、导入都要有上级部门，所以一起建好最上级部门。
func (b Builtin) Create(ctx context.Context) (BuiltinResult, error) {
	var res BuiltinResult
	hash, err := b.password(ctx, &res)
	if err != nil {
		return BuiltinResult{}, err
	}
	err = b.inTx(ctx, func(q *db.Queries, now time.Time) error {
		snap, err := org.LockSnapshot(ctx, q) // 和后台写组织数据依次进行
		if err != nil {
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
		// 有人抢先用 admin 申请过账号：作废，免得他用申请时设的密码冒充申请人查进度
		if res.Voided, err = q.DeleteOpenRegistration(ctx, BuiltinUsername); err != nil {
			return err
		}
		x := &change{q: q, now: now}
		seq, err := x.next(ctx)
		if err != nil {
			return err
		}
		if len(snap.LiveDepts()) == 0 {
			if res.RootDept, _, err = x.insertDept(ctx, 0, "/", rootDeptName, "", 1, protocol.AdminSourceManual); err != nil {
				return err
			}
		}
		pinyin, _ := org.Pinyin(builtinName)
		res.UserID, err = q.InsertAdminUser(ctx, db.InsertAdminUserParams{Username: BuiltinUsername, DisplayName: builtinName, Pinyin: pinyin,
			PasswordHash: hash, Source: protocol.AdminSourceBuiltin, MustChangePassword: true, OrgSeq: seq, CreatedAt: now, UpdatedAt: now})
		if err != nil {
			return err
		}
		return q.InsertUserRole(ctx, db.InsertUserRoleParams{UserID: res.UserID, Role: protocol.AuthRoleSysadmin, CreatedAt: now})
	})
	if err != nil {
		return BuiltinResult{}, err
	}
	return res, nil
}

// ResetPassword 换成新的随机初始密码并解除锁定，登录后必须改密；同时吊销它全部终端的令牌和设备证书，结束单点登录会话。
// 在线的终端由 im-server 断开（auth.Service 的 WatchRevoked）。
func (b Builtin) ResetPassword(ctx context.Context) (BuiltinResult, error) {
	var res BuiltinResult
	var out *auth.ForcedLogout
	hash, err := b.password(ctx, &res)
	if err != nil {
		return BuiltinResult{}, err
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
		if out, err = b.Accounts.ForceLogout(ctx, q, u.ID, "", protocol.WSKickAdmin); err != nil {
			return err
		}
		res.UserID, res.Devices = u.ID, len(out.Devices)
		return nil
	})
	if err != nil {
		return BuiltinResult{}, err
	}
	out.Done(false)
	return res, nil
}

func errNotBuiltin(username string) error {
	return fmt.Errorf("账号 %s 已存在，但不是系统内置管理员，请先在后台把这个人的工号改掉", username)
}

// password 按现在的密码规则生成初始密码放进 res，返回它的哈希。
func (b Builtin) password(ctx context.Context, res *BuiltinResult) (string, error) {
	st, err := settings.New(b.DB).LoginSettings(ctx)
	if err != nil {
		return "", err
	}
	res.Password = auth.InitialPassword(st.Password)
	return b.Accounts.HashPassword(res.Password)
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
