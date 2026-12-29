package admin

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

// 重置密码、解除锁定和锁定账号列表（docs/api/http/admin.md「POST /api/v1/admin/users/{user_id}/reset-password」）。

func (h *Handler) resetPassword(c *gin.Context, a *Actor) (int, any, error) {
	resp, err := h.svc.ResetPassword(c.Request.Context(), a, pathID(c, "user_id"))
	return http.StatusOK, resp, err
}

// ResetPassword 换成新的随机初始密码并解除锁定，同时吊销此人全部终端的令牌和设备证书。初始密码只在返回值里出现一次。
func (s *Service) ResetPassword(ctx context.Context, a *Actor, userID int64) (*protocol.AdminPasswordResetResponse, error) {
	check := func(q *db.Queries, a *Actor) (*person, error) {
		p, err := find(ctx, q, a, userID)
		if err != nil {
			return nil, err
		}
		if err := a.mayReset(p); err != nil {
			return nil, err
		}
		switch {
		case p.builtin():
			return nil, fail(http.StatusForbidden, protocol.CodeAdminBuiltinAccount,
				"系统内置管理员的密码不能在后台重置，请本人修改或在服务器上用 imctl 重置", nil)
		case p.disabled():
			return nil, conflict("账号已禁用，不能重置密码")
		}
		return p, nil
	}
	if _, err := check(s.q, a); err != nil { // 先查一遍，免得白算密码哈希；事务里再查
		return nil, err
	}
	var hash string
	password, mustChange, err := s.initialPassword(ctx, &hash)
	if err != nil {
		return nil, err
	}
	done := func() {}
	err = s.change(ctx, a, anyAdmin, func(x *change) error {
		p, err := check(x.q, x.a)
		if err != nil {
			return err
		}
		if err := x.q.SetUserPassword(ctx, db.SetUserPasswordParams{PasswordHash: hash, MustChangePassword: mustChange,
			UpdatedAt: x.now, ID: p.ID}); err != nil {
			return err
		}
		out, err := s.accounts.ForceLogout(ctx, x.q, p.ID, "", protocol.WSKickAdmin)
		if err != nil {
			return err
		}
		done = func() { out.Done(true) }
		x.log(entry{action: "admin.user.reset_password", target: p.target(), label: p.label(), summary: "重置" + p.label() + "的密码",
			detail: map[string]any{"revoked_devices": len(out.Devices)}})
		return nil
	})
	if err != nil {
		return nil, err
	}
	done()
	// 上一次重置已经提交、却没有返回成功的，那时的登录已经失效，长连接还在：一起断开。
	for _, d := range s.gateway.OnlineDevices() {
		if d.UserID == userID {
			s.accounts.KickOnline(d.DeviceID, protocol.WSKickAdmin)
		}
	}
	return &protocol.AdminPasswordResetResponse{InitialPassword: password, MustChangePassword: mustChange}, nil
}

func (h *Handler) unlockUser(c *gin.Context, a *Actor) (int, any, error) {
	ctx, userID := c.Request.Context(), pathID(c, "user_id")
	return http.StatusNoContent, nil, h.svc.change(ctx, a, sysOnly, func(x *change) error {
		p, err := find(ctx, x.q, x.a, userID)
		if err != nil {
			return err
		}
		if !p.locked(x.now) {
			return nil // 没有锁定：不写日志
		}
		x.log(entry{action: "admin.user.unlock", target: p.target(), label: p.label(), summary: "解除" + p.label() + "的锁定"})
		return x.q.UnlockUser(ctx, db.UnlockUserParams{UpdatedAt: x.now, ID: p.ID})
	})
}

func (h *Handler) lockedUsers(c *gin.Context, a *Actor) (int, any, error) {
	ctx, now := c.Request.Context(), h.svc.now()
	all, err := people(ctx, h.svc.q, a.snap, 0)
	if err != nil {
		return 0, nil, err
	}
	resp := protocol.AdminLockedUserListResponse{Items: []protocol.AdminLockedUser{}}
	for _, p := range all {
		if p.state(now) == protocol.AdminUserStateLocked { // 已禁用的不算，解锁也登录不了
			resp.Items = append(resp.Items, protocol.AdminLockedUser{User: p.ref(), Username: p.Username, Source: p.Source,
				LockedAt: p.LockedAt.Time, LockedUntil: p.LockedUntil.Time, IP: p.FailedIp, FailedCount: int(p.FailedCount)})
		}
	}
	slices.SortStableFunc(resp.Items, func(x, y protocol.AdminLockedUser) int { return y.LockedAt.Compare(x.LockedAt) })
	h.svc.record(ctx, a, entry{action: "admin.locked_user.query", summary: fmt.Sprintf("查看锁定账号，共 %d 个", len(resp.Items)),
		detail: map[string]any{"total": len(resp.Items)}})
	return http.StatusOK, resp, nil
}
