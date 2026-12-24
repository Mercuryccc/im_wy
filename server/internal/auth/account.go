package auth

import (
	"context"
	"net/http"
	"sort"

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

// PasswordPolicy 是 GET /api/v1/auth/password-policy。
func (s *Service) PasswordPolicy(ctx context.Context) (*protocol.AuthPasswordPolicy, error) {
	st, err := s.loginSettings(ctx)
	if err != nil {
		return nil, err
	}
	v := policyView(st.Password)
	return &v, nil
}

// ChangePassword 是 POST /api/v1/auth/password。当前密码输错计入登录的失败次数；
// 成功后清除须改密标记，本账号其他终端全部下线（kicked：password_changed），当前终端保持登录。
func (s *Service) ChangePassword(ctx context.Context, p Principal, req protocol.AuthChangePasswordRequest, ip string) error {
	fields := map[string]string{}
	if req.OldPassword == "" {
		fields["old_password"] = "required"
	}
	if req.NewPassword == "" {
		fields["new_password"] = "required"
	}
	if len(fields) > 0 {
		return invalidRequest(fields)
	}
	st, err := s.loginSettings(ctx)
	if err != nil {
		return err
	}
	var fail *Error
	var kicks []kicked
	err = s.store.InTx(ctx, func(tx Store) error {
		u, err := tx.LockUser(ctx, p.UserID)
		if err != nil {
			return err
		}
		if fail, err = s.checkUserPassword(ctx, tx, u, u.PasswordHash, req.OldPassword, wrongOld, st.Password, ip); fail != nil || err != nil {
			return err
		}
		if failed := failedRules(st.Password, u.Username, req.NewPassword); len(failed) > 0 {
			fail = weakPassword(st.Password, failed, "新密码不符合密码要求")
			return nil
		}
		hash, err := s.hasher.Hash(req.NewPassword)
		if err != nil {
			return err
		}
		if err := tx.SetUserPassword(ctx, u.ID, hash, false, s.now()); err != nil {
			return err
		}
		kicks, err = s.revokeActive(ctx, tx, u.ID, protocol.WSKickPasswordChanged, ip, func(a ActiveSession) bool {
			return a.DeviceID != p.DeviceID
		})
		return err
	})
	if err != nil {
		return err
	}
	if fail != nil {
		s.recordLocked(ctx, s.person(ctx, p.UserID), fail, ip)
		return fail
	}
	s.notifyKicked(ctx, kicks, ip)
	s.record(ctx, "auth.password_changed", s.person(ctx, p.UserID), ip, "修改密码", map[string]any{"device_id": p.DeviceID})
	return nil
}

// Devices 是 GET /api/v1/auth/devices：本人登录状态有效的终端，本终端在最前，其余按登录时间从新到旧。
func (s *Service) Devices(ctx context.Context, p Principal) (*protocol.AuthDeviceListResponse, error) {
	st, err := s.loginSettings(ctx)
	if err != nil {
		return nil, err
	}
	now := s.now()
	active, err := s.store.ActiveSessions(ctx, p.UserID, now)
	if err != nil {
		return nil, err
	}
	items := []protocol.AuthDevice{}
	seen := map[string]bool{}
	for i := len(active) - 1; i >= 0; i-- { // 从最近登录的开始，一个终端只列一次
		a := active[i]
		if seen[a.DeviceID] {
			continue
		}
		seen[a.DeviceID] = true
		d := protocol.AuthDevice{ID: a.DeviceID, Platform: a.Platform, Name: a.Name, ClientVersion: a.ClientVersion,
			IP: a.IP, LoggedInAt: a.LoggedInAt, LastSeenAt: a.LastSeenAt, Online: s.notifier.Online(a.DeviceID),
			Current: a.DeviceID == p.DeviceID}
		if d.Online {
			t := now
			d.LastSeenAt = &t
		}
		items = append(items, d)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Current != items[j].Current {
			return items[i].Current
		}
		return items[i].LoggedInAt.After(items[j].LoggedInAt)
	})
	limits := make([]protocol.AuthDeviceLimit, 0, 3)
	for _, c := range []string{protocol.AuthDeviceClassWindows, protocol.AuthDeviceClassWeb, protocol.AuthDeviceClassMobile} {
		limits = append(limits, protocol.AuthDeviceLimit{Class: c, Max: deviceLimit(st.DeviceLimits, c)})
	}
	onExceed := st.OnExceed
	if onExceed != protocol.AuthOnExceedReject {
		onExceed = protocol.AuthOnExceedKickOldest
	}
	return &protocol.AuthDeviceListResponse{Items: items, Limits: limits, OnExceed: onExceed}, nil
}

// LogoutDevice 是 POST /api/v1/auth/devices/{device_id}/logout：让本人的另一个终端下线（kicked：self_logout）。
func (s *Service) LogoutDevice(ctx context.Context, p Principal, deviceID, ip string) error {
	if deviceID == p.DeviceID {
		return newError(http.StatusBadRequest, protocol.CodeInvalidRequest, "这是本机，退出本机请用退出登录",
			map[string]any{"fields": map[string]string{"device_id": "current"}})
	}
	var kicks []kicked
	err := s.store.InTx(ctx, func(tx Store) error {
		var err error
		kicks, err = s.revokeActive(ctx, tx, p.UserID, protocol.WSKickSelfLogout, ip, func(a ActiveSession) bool {
			return a.DeviceID == deviceID
		})
		return err
	})
	if err != nil {
		return err
	}
	if len(kicks) == 0 {
		return newError(http.StatusNotFound, protocol.CodeNotFound, "终端不存在或已经下线", nil)
	}
	s.notifyKicked(ctx, kicks, ip)
	return nil
}

// LogoutOthers 是 POST /api/v1/auth/logout-others：让本人除本终端外的全部终端下线；没有其他终端时也成功。
func (s *Service) LogoutOthers(ctx context.Context, p Principal, ip string) error {
	var kicks []kicked
	err := s.store.InTx(ctx, func(tx Store) error {
		var err error
		kicks, err = s.revokeActive(ctx, tx, p.UserID, protocol.WSKickSelfLogout, ip, func(a ActiveSession) bool {
			return a.DeviceID != p.DeviceID
		})
		return err
	})
	if err != nil {
		return err
	}
	s.notifyKicked(ctx, kicks, ip)
	return nil
}
