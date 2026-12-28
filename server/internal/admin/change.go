package admin

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"im/server/internal/db"
	"im/server/internal/mysql"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

// change 是一次写组织数据的事务：开头锁住组织变更序号，在事务里重新读组织数据和操作人的角色，所以权限和重复校验
// 到提交时仍然成立，并发的后台操作依次进行。
type change struct {
	q    *db.Queries
	a    *Actor // 事务里重新读的角色和管理范围，a.snap 是改之前的组织数据
	now  time.Time
	seq  int64 // 这个事务取到的组织变更序号；还没取时为 0
	logs []entry

	spaces []spaceChange
}

// spaceChange 是提交后要通知文件库的一次变化：users 在 depts 的部门空间里的身份，或这些空间的名称变了。
type spaceChange struct{ depts, users []int64 }

// spacesChanged 记下提交后要通知文件库的变化。
func (x *change) spacesChanged(depts []int64, users ...int64) {
	if len(depts) > 0 && len(users) > 0 {
		x.spaces = append(x.spaces, spaceChange{depts, users})
	}
}

// change 执行 fn 并提交；fn 返回错误时全部不生效。提交后写 fn 记下的操作日志，组织数据有变化时通知在线终端。
func (s *Service) change(ctx context.Context, actor *Actor, n need, fn func(x *change) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开始事务：%w", err)
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	snap, err := org.LockSnapshot(ctx, q)
	if err != nil {
		return err
	}
	x := &change{q: q, a: &Actor{UserID: actor.UserID, DeviceID: actor.DeviceID, IP: actor.IP}, now: s.now()}
	if err := x.a.load(ctx, q, snap); err != nil {
		return err
	}
	if err := x.a.allowed(n); err != nil {
		return err
	}
	if err := fn(x); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交事务：%w", err)
	}
	ctx = context.WithoutCancel(ctx) // 已经生效，请求中断也要写日志、通知
	for _, e := range x.logs {
		s.record(ctx, x.a, e)
	}
	if x.seq != 0 {
		s.notifier.OrgChanged(ctx)
	}
	s.groups.DeptsChanged() // 只改角色时不取序号，群管理员也要跟着变
	for _, c := range x.spaces {
		s.spaces.DeptsChanged(ctx, c.depts, c.users)
	}
	return nil
}

// next 取组织变更序号；一个事务只取一次。
func (x *change) next(ctx context.Context) (int64, error) {
	if x.seq != 0 {
		return x.seq, nil
	}
	seq, err := x.q.NextOrgSeq(ctx)
	if err != nil {
		return 0, fmt.Errorf("取组织变更序号：%w", err)
	}
	x.seq = seq
	return seq, nil
}

// nextFull 同 next，并要求客户端全量同步通讯录：移动、删除部门和改可见性规则时用。要在这个事务的 next 之前调用。
func (x *change) nextFull(ctx context.Context) (int64, error) {
	if x.seq != 0 {
		return 0, errors.New("nextFull 要在 next 之前调用")
	}
	seq, err := x.q.NextOrgSeqFull(ctx)
	if err != nil {
		return 0, fmt.Errorf("取组织变更序号：%w", err)
	}
	x.seq = seq
	return seq, nil
}

// log 记下提交后要写的操作日志。
func (x *change) log(e entry) { x.logs = append(x.logs, e) }

// checkUsername 检查工号能不能用：没有账号（except 除外）也没有待审核的注册申请，不区分大小写。
func (x *change) checkUsername(ctx context.Context, all []*person, no string, except int64) error {
	taken := false
	for _, p := range all {
		taken = taken || p.ID != except && strings.EqualFold(p.Username, no)
	}
	if !taken {
		reg, err := x.q.GetRegistrationByUsername(ctx, no)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		taken = err == nil && reg.Status == protocol.AuthRegStatusPending
	}
	if taken {
		return fail(http.StatusConflict, protocol.CodeAuthUsernameTaken, "工号 "+no+" 已有账号或待审核的注册申请", nil)
	}
	return nil
}

// checkUnique 检查手机号、邮箱（空表示不查）有没有别人在用。
func (x *change) checkUnique(all []*person, phone, email string, except int64) error {
	for _, c := range []struct {
		field, v, msg string
		of            func(p *person) string
	}{
		{"phone", phone, "手机号已被其他人员使用", func(p *person) string { return p.Phone }},
		{"email", email, "邮箱已被其他人员使用", func(p *person) string { return p.Email.String }},
	} {
		for _, p := range all {
			if c.v == "" || p.ID == except || !strings.EqualFold(c.of(p), c.v) {
				continue
			}
			details := map[string]any{"field": c.field}
			if x.a.sees(p) { // 管理范围外的人不透露是谁
				details["user_id"] = p.ID
			}
			return fail(http.StatusConflict, protocol.CodeConflict, c.msg, details)
		}
	}
	return nil
}

// duplicate 把保存人员时的唯一键冲突换成 409。checkUsername、checkUnique 已经查过，走到这里的是数据库认为相同、
// 程序认为不同的旧数据，如只差全半角。
func duplicate(err error) error {
	switch mysql.DuplicateKey(err) {
	case "uk_users_email":
		return fail(http.StatusConflict, protocol.CodeConflict, "邮箱已被其他人员使用", map[string]any{"field": "email"})
	case "uk_users_username":
		return fail(http.StatusConflict, protocol.CodeAuthUsernameTaken, "工号已有账号", nil)
	}
	return err
}

// newUser 是要新建的账号，字段都已检查过。
type newUser struct {
	name, no, phone, email, joinedOn, office string
	source                                   string
	passwordHash                             string
	mustChange                               bool
	depts                                    []protocol.OrgMembership
}

// insertUser 建账号和所属关系，返回用户 ID。同一工号已退回的注册申请随之作废。
func (x *change) insertUser(ctx context.Context, n newUser) (int64, error) {
	seq, err := x.next(ctx)
	if err != nil {
		return 0, err
	}
	pinyin, _ := org.Pinyin(n.name)
	id, err := x.q.InsertAdminUser(ctx, db.InsertAdminUserParams{Username: n.no, EmployeeNo: n.no, DisplayName: n.name, Pinyin: pinyin,
		PasswordHash: n.passwordHash, Phone: n.phone, Email: nullString(n.email), JoinedOn: nullDate(n.joinedOn),
		Office: n.office, Source: n.source,
		MustChangePassword: n.mustChange, OrgSeq: seq, CreatedAt: x.now, UpdatedAt: x.now})
	if err != nil {
		return 0, duplicate(err)
	}
	if err := x.q.DeleteRejectedRegistration(ctx, n.no); err != nil {
		return 0, err
	}
	return id, x.setDepts(ctx, id, nil, n.depts)
}

// setDepts 把此人的所属部门从 before 换成 after，并给涉及的部门记变更序号。人员行由调用方记。
func (x *change) setDepts(ctx context.Context, userID int64, before, after []protocol.OrgMembership) error {
	seq, err := x.next(ctx)
	if err != nil {
		return err
	}
	if len(before) > 0 {
		if err := x.q.DeleteUserDepartments(ctx, userID); err != nil {
			return err
		}
	}
	var touched []int64
	for _, m := range before {
		touched = append(touched, m.DeptID)
	}
	for _, m := range after {
		if err := x.q.InsertUserDepartment(ctx, db.InsertUserDepartmentParams{UserID: userID, DeptID: m.DeptID, Title: m.Title,
			IsPrimary: m.Primary, Sort: int32(m.Sort), OrgSeq: seq}); err != nil { //nolint:gosec // 排序号不超过 org.SortMax
			return err
		}
		touched = append(touched, m.DeptID)
	}
	var spaces []int64
	for _, d := range touched {
		spaces = append(spaces, x.a.snap.Ancestors(d)...) // 部门空间的成员含下级部门的人
	}
	x.spacesChanged(spaces, userID)
	return x.a.snap.TouchDepts(ctx, x.q, seq, touched)
}

func nullTime(t time.Time) sql.NullTime { return sql.NullTime{Time: t, Valid: !t.IsZero()} }

func nullID(id int64) sql.NullInt64 { return sql.NullInt64{Int64: id, Valid: id != 0} }

func nullString(v string) sql.NullString { return sql.NullString{String: v, Valid: v != ""} }

// nullDate 换算 YYYY-MM-DD；格式已检查过，空表示没有。
func nullDate(v string) sql.NullTime {
	t, err := time.Parse(time.DateOnly, v)
	return sql.NullTime{Time: t, Valid: err == nil}
}
