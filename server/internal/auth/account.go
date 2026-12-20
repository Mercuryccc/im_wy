package auth

import (
	"context"

	"im/server/internal/protocol"
)

// wsCloseNormal 是本人退出登录时断开本终端连接用的关闭码，客户端不重连（docs/api/stub.md 待确认 3 的做法）。
const wsCloseNormal = 1000

// Me 是 GET /api/v1/auth/me：当前用户和管理角色。部门管理员的部门已不存在时不列这条角色。
func (s *Service) Me(ctx context.Context, p Principal) (*protocol.AuthMeResponse, error) {
	u, err := s.store.UserByID(ctx, p.UserID)
	if err != nil {
		return nil, err
	}
	roles, err := s.store.UserRoles(ctx, p.UserID)
	if err != nil {
		return nil, err
	}
	var deptIDs []int64
	for _, r := range roles {
		if r.Role == protocol.AuthRoleDeptAdmin {
			deptIDs = append(deptIDs, r.DeptID)
		}
	}
	names := map[int64]string{}
	if len(deptIDs) > 0 {
		if names, err = s.depts.Names(ctx, deptIDs); err != nil {
			return nil, err
		}
	}
	out := &protocol.AuthMeResponse{ID: u.ID, Username: u.Username, DisplayName: u.DisplayName,
		MustChangePassword: u.MustChangePassword, Roles: []protocol.AuthRole{}}
	for _, r := range roles {
		switch r.Role {
		case protocol.AuthRoleSysadmin:
			out.Roles = append(out.Roles, protocol.AuthRole{Role: r.Role})
		case protocol.AuthRoleDeptAdmin:
			if name, ok := names[r.DeptID]; ok {
				out.Roles = append(out.Roles, protocol.AuthRole{Role: r.Role, Dept: &protocol.DeptRef{ID: r.DeptID, Name: name}})
			}
		}
	}
	return out, nil
}
