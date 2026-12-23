package admin

import (
	"context"

	"im/server/internal/db"
	"im/server/internal/org"
	"im/server/internal/protocol"
)

// Actor 是发起请求的管理员。角色和管理范围在每个请求里从 user_roles 重新读，写操作在事务里再读一次。
type Actor struct {
	UserID   int64
	DeviceID string
	IP       string

	sysadmin bool
	depts    []int64        // 被任命的部门（部门管理员），只含现在还在部门树上的
	managed  map[int64]bool // 管理范围：被任命的部门和它们的全部下级部门，多个时取并集
	snap     *org.Snapshot
}

// load 读出角色，按组织快照 snap 算出管理范围。
func (a *Actor) load(ctx context.Context, q *db.Queries, snap *org.Snapshot) error {
	roles, err := q.ListUserRoles(ctx, a.UserID)
	if err != nil {
		return err
	}
	a.sysadmin, a.depts, a.managed, a.snap = false, nil, map[int64]bool{}, snap
	for _, r := range roles {
		switch r.Role {
		case protocol.AuthRoleSysadmin:
			a.sysadmin = true
		case protocol.AuthRoleDeptAdmin:
			if snap.Live(r.DeptID) {
				a.depts = append(a.depts, r.DeptID)
			}
			for _, d := range snap.Subtree(r.DeptID) {
				a.managed[d] = true
			}
		}
	}
	return nil
}

// admin 报告有没有任何管理角色。
func (a *Actor) admin() bool { return a.sysadmin || len(a.depts) > 0 }

// role 是操作日志里的身份。没有管理角色的人（被拒绝的请求）按普通用户记。
func (a *Actor) role() string {
	switch {
	case a.sysadmin:
		return protocol.AuthRoleSysadmin
	case len(a.depts) > 0:
		return protocol.AuthRoleDeptAdmin
	}
	return "user"
}

// authorize 读出 a 的角色和管理范围，并检查能不能调用要求为 n 的接口。
func (s *Service) authorize(ctx context.Context, a *Actor, n need) error {
	snap, err := s.org.Snapshot(ctx)
	if err != nil {
		return err
	}
	if err := a.load(ctx, s.q, snap); err != nil {
		return err
	}
	return a.allowed(n)
}

// allowed 检查 a 的角色能不能调用要求为 n 的接口。
func (a *Actor) allowed(n need) error {
	switch {
	case !a.admin():
		return forbidden("只有系统管理员和部门管理员能使用管理后台")
	case n == sysOnly && !a.sysadmin:
		return forbidden("只有系统管理员能使用这项功能")
	}
	return nil
}
