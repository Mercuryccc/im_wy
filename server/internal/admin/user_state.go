package admin

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/im"
	"im/server/internal/protocol"
)

// 禁用和恢复账号（docs/api/http/admin.md「POST /api/v1/admin/users/{user_id}/disable」）。

const (
	disableCleanup = time.Minute      // 禁用提交后转让群主、删除共享的最长用时；请求中断后也做完
	rereadTimeout  = 10 * time.Second // 做完后重新读人员的时限
)

func conflict(msg string) *Error { return fail(http.StatusConflict, protocol.CodeConflict, msg, nil) }

// mayWrite 是部门管理员对此人做写操作的条件：不是系统管理员，主部门在管理范围内。
func (a *Actor) mayWrite(p *person, msg string) error {
	if !a.sysadmin && (p.sysadmin() || !a.inScope(p.primary())) {
		return forbidden(msg)
	}
	return nil
}

// mayReset 另外要求此人没有管理范围外的部门管理员角色：重置密码的人能看到初始密码，否则可以借他的账号管理范围外的部门。
func (a *Actor) mayReset(p *person) error {
	if err := a.mayWrite(p, "不能重置系统管理员或主部门不在你管理范围内的人员的密码"); err != nil || a.sysadmin {
		return err
	}
	if slices.ContainsFunc(p.roles, func(r protocol.AuthRole) bool { return r.Dept != nil && !a.inScope(r.Dept.ID) }) {
		return forbidden("此人还管理你管理范围外的部门，请联系系统管理员重置密码")
	}
	return nil
}

// lastSysadmin 报告此人是不是最后一名账号正常的系统管理员。
func (x *change) lastSysadmin(ctx context.Context, p *person) (bool, error) {
	if !p.sysadmin() || p.disabled() {
		return false, nil
	}
	all, err := people(ctx, x.q, x.a.snap, 0)
	if err != nil {
		return false, err
	}
	return !slices.ContainsFunc(all, func(o *person) bool { return o.ID != p.ID && o.sysadmin() && !o.disabled() }), nil
}

func errLastSysadmin() *Error {
	return fail(http.StatusConflict, protocol.CodeAdminLastSysadmin, "至少要保留一名账号正常的系统管理员", nil)
}

func (h *Handler) disableUser(c *gin.Context, a *Actor) (int, any, error) {
	var req protocol.AdminUserDisableRequest
	if err := bindJSON(c, &req); err != nil {
		return 0, nil, err
	}
	resp, err := h.svc.DisableUser(c.Request.Context(), a, pathID(c, "user_id"), req.Reason)
	return http.StatusOK, resp, err
}

// DisableUser 禁用账号：标记、撤销管理角色、吊销令牌和设备证书在一个事务里；提交后逐群转让群主、删除文件夹共享。
// 账号已经禁用时只补做提交后的步骤，没有可补的才返回 409。
func (s *Service) DisableUser(ctx context.Context, a *Actor, userID int64, reason string) (*protocol.AdminUserDisableResponse, error) {
	reason = strings.TrimSpace(reason)
	if utf8.RuneCountInString(reason) > nameMax {
		return nil, invalid("reason", "too_long")
	}
	var p *person
	var out *auth.ForcedLogout
	again := false
	err := s.change(ctx, a, anyAdmin, func(x *change) (err error) {
		if p, err = find(ctx, x.q, x.a, userID); err != nil {
			return err
		}
		if err := x.a.mayWrite(p, "不能禁用系统管理员或主部门不在你管理范围内的人员"); err != nil {
			return err
		}
		last, err := x.lastSysadmin(ctx, p)
		switch {
		case err != nil:
			return err
		case p.builtin():
			return fail(http.StatusForbidden, protocol.CodeAdminBuiltinAccount, "系统内置管理员不能禁用", nil)
		case p.disabled():
			again = true
			return nil
		case last:
			return errLastSysadmin()
		case p.ID == a.UserID:
			return fail(http.StatusConflict, protocol.CodeAdminSelfOperation, "不能禁用自己", nil)
		}
		seq, err := x.next(ctx)
		if err != nil {
			return err
		}
		if err := x.q.SetUserDisabled(ctx, db.SetUserDisabledParams{Status: "disabled", DisabledReason: nullString(reason),
			DisabledAt: nullTime(x.now), OrgSeq: seq, UpdatedAt: x.now, ID: p.ID}); err != nil {
			return err
		}
		if err := x.q.DeleteUserRoles(ctx, p.ID); err != nil {
			return err
		}
		if out, err = s.accounts.ForceLogout(ctx, x.q, p.ID, "", protocol.WSKickAccountDisabled); err != nil {
			return err
		}
		summary := "禁用账号 " + p.label()
		if reason != "" {
			summary += "，原因：" + reason
		}
		x.log(entry{action: "admin.user.disable", target: p.target(), label: p.label(), summary: summary,
			detail: map[string]any{"reason": reason, "revoked_devices": len(out.Devices), "revoked_roles": p.roles}})
		return nil
	})
	if err != nil {
		return nil, err
	}
	kicked := 0
	if !again {
		out.Done(true)
	} else {
		for _, d := range s.gateway.OnlineDevices() { // 禁用的账号没有有效的登录，还连着的都是上次没有断开的
			if d.UserID == p.ID && s.accounts.KickOnline(d.DeviceID, protocol.WSKickAccountDisabled) {
				kicked++
			}
		}
	}

	// 账号已经停用，下面的步骤失败时不让请求失败，标明没有做完；再禁用一次会接着做。没删掉的共享在停用期间也不起作用。
	ctx = context.WithoutCancel(ctx)
	cctx, cancel := context.WithTimeout(ctx, s.cleanup)
	transferred, left, groupErr := s.groups.TransferOwnedGroups(cctx, p.ID)
	shares, shareErr := s.spaces.UserDisabled(cctx, p.ID)
	cancel()
	incomplete := groupErr != nil || shareErr != nil
	if incomplete {
		s.log.ErrorContext(ctx, "停用账号后的处理没有做完", "user_id", p.ID, "groups_err", groupErr, "shares_err", shareErr)
	}
	if again && kicked == 0 && len(transferred) == 0 && shares == 0 && !incomplete {
		return nil, conflict("账号已经是禁用状态")
	}
	if incomplete || kicked > 0 || len(transferred) > 0 || len(left) > 0 || shares > 0 {
		summary := fmt.Sprintf("禁用账号 %s后转让群主 %d 个群，删除文件夹共享 %d 个", p.label(), len(transferred), shares)
		detail := map[string]any{"transferred": transfers(transferred), "untransferred": append([]int64{}, left...), "removed_shares": shares}
		if kicked > 0 {
			summary += fmt.Sprintf("，断开还连着的终端 %d 个", kicked)
			detail["kicked_devices"] = kicked
		}
		if incomplete {
			summary += "，没有做完"
			detail["incomplete"] = true
		}
		s.record(ctx, a, entry{action: "admin.user.disable_cleanup", target: p.target(), label: p.label(), summary: summary, detail: detail})
	}
	ctx, cancel = context.WithTimeout(ctx, rereadTimeout)
	defer cancel()
	u, err := s.reread(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	return &protocol.AdminUserDisableResponse{User: *u, TransferredGroups: len(transferred), UntransferredGroups: len(left), Incomplete: incomplete}, nil
}

func transfers(list []im.OwnerTransfer) []map[string]int64 {
	out := []map[string]int64{}
	for _, t := range list {
		out = append(out, map[string]int64{"conv_id": t.ConvID, "new_owner_id": t.NewOwner})
	}
	return out
}

func (h *Handler) enableUser(c *gin.Context, a *Actor) (int, any, error) {
	u, err := h.svc.EnableUser(c.Request.Context(), a, pathID(c, "user_id"))
	return http.StatusOK, u, err
}

// EnableUser 恢复已禁用的账号。密码不变；禁用时撤销的管理角色、转走的群主和删掉的共享都不恢复。
func (s *Service) EnableUser(ctx context.Context, a *Actor, userID int64) (*protocol.AdminUser, error) {
	err := s.change(ctx, a, anyAdmin, func(x *change) error {
		p, err := find(ctx, x.q, x.a, userID)
		if err != nil {
			return err
		}
		if err := x.a.mayWrite(p, "不能恢复主部门不在你管理范围内的人员"); err != nil {
			return err
		}
		if !p.disabled() {
			return conflict("账号不是禁用状态")
		}
		seq, err := x.next(ctx)
		if err != nil {
			return err
		}
		x.log(entry{action: "admin.user.enable", target: p.target(), label: p.label(), summary: "恢复账号 " + p.label()})
		return x.q.SetUserDisabled(ctx, db.SetUserDisabledParams{Status: "active", OrgSeq: seq, UpdatedAt: x.now, ID: p.ID})
	})
	if err != nil {
		return nil, err
	}
	return s.reread(ctx, userID)
}
