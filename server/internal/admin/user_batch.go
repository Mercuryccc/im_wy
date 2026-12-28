package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"im/server/internal/org"
	"im/server/internal/protocol"
)

// 批量禁用、重置密码和调部门（docs/api/http/admin.md「POST /api/v1/admin/users/batch」）。

const batchMax = 200

func checkBatch(snap *org.Snapshot, req protocol.AdminUserBatchRequest) error {
	fields := map[string]string{}
	switch req.Action {
	case protocol.AdminBatchDisable, protocol.AdminBatchResetPassword:
	case protocol.AdminBatchMoveDept:
		for key, id := range map[string]int64{"from_dept_id": req.FromDeptID, "to_dept_id": req.ToDeptID} {
			switch {
			case id <= 0:
				fields[key] = "required"
			case !snap.Live(id):
				fields[key] = "not_found"
			}
		}
	default:
		fields["action"] = "invalid"
	}
	switch {
	case len(req.UserIDs) == 0:
		fields["user_ids"] = "required"
	case len(req.UserIDs) > batchMax:
		fields["user_ids"] = "too_many"
	}
	if utf8.RuneCountInString(strings.TrimSpace(req.Reason)) > nameMax {
		fields["reason"] = "too_long"
	}
	if len(fields) > 0 {
		return invalidFields(fields)
	}
	return nil
}

func (h *Handler) batchUsers(c *gin.Context, a *Actor) (int, any, error) {
	var req protocol.AdminUserBatchRequest
	if err := bindJSON(c, &req); err != nil {
		return 0, nil, err
	}
	if err := checkBatch(a.snap, req); err != nil {
		return 0, nil, err
	}
	if req.Action == protocol.AdminBatchMoveDept {
		var outside []string
		if !a.inScope(req.FromDeptID) {
			outside = append(outside, "from_dept_id")
		}
		if !a.inScope(req.ToDeptID) {
			outside = append(outside, "to_dept_id")
		}
		if outside != nil {
			return 0, nil, forbidden("只能在你管理的部门之间调整", outside...)
		}
	}
	resp, err := h.svc.batch(c.Request.Context(), a, req)
	if err != nil {
		return 0, nil, err
	}
	var denied []int64
	for _, r := range resp.Items {
		if r.Err != nil && r.Err.Code == protocol.CodeForbidden {
			denied = append(denied, r.UserID)
		}
	}
	if denied != nil { // 整个请求是 200，越权的人合成一条，不逐人写
		h.svc.record(c.Request.Context(), a, entry{action: "admin.denied", summary: fmt.Sprintf("没有权限：批量操作里的 %d 人", len(denied)),
			detail: map[string]any{"method": c.Request.Method, "path": c.Request.URL.Path, "action": req.Action, "user_ids": denied}})
	}
	return http.StatusOK, resp, nil
}

// batch 逐人执行，每人一个事务，互不影响。
func (s *Service) batch(ctx context.Context, a *Actor, req protocol.AdminUserBatchRequest) (*protocol.AdminUserBatchResponse, error) {
	resp := &protocol.AdminUserBatchResponse{Items: make([]protocol.AdminUserBatchResult, 0, len(req.UserIDs))}
	if req.Action != protocol.AdminBatchResetPassword {
		defer s.groups.HoldDepts()()
	}
	for _, id := range req.UserIDs {
		res := protocol.AdminUserBatchResult{UserID: id}
		var err error
		switch req.Action {
		case protocol.AdminBatchDisable:
			var d *protocol.AdminUserDisableResponse
			if d, err = s.DisableUser(ctx, a, id, req.Reason); err == nil {
				res.Incomplete = d.Incomplete
			}
		case protocol.AdminBatchResetPassword:
			var p *protocol.AdminPasswordResetResponse
			if p, err = s.ResetPassword(ctx, a, id); err == nil {
				res.InitialPassword = p.InitialPassword
			}
		case protocol.AdminBatchMoveDept:
			err = s.moveDept(ctx, a, id, req.FromDeptID, req.ToDeptID)
		}
		var e *Error
		switch {
		case err == nil:
			res.OK = true
		case errors.As(err, &e):
			res.Err = &protocol.Error{Code: e.Body.Code, Msg: e.Body.Msg}
		default: // 前面的人已经做完，照实返回，不让整个请求失败
			s.log.ErrorContext(ctx, "批量操作失败", "action", req.Action, "user_id", id, "err", err)
			res.Err = &protocol.Error{Code: protocol.CodeInternal, Msg: "服务器出错了，请稍后再试"}
		}
		resp.Items = append(resp.Items, res)
	}
	return resp, nil
}

// moveDept 把此人在 from 部门的所属关系换成 to 部门，职务、主部门标记和排序沿用；本来不在 from 的人跳过。
func (s *Service) moveDept(ctx context.Context, a *Actor, userID, from, to int64) error {
	return s.change(ctx, a, anyAdmin, func(x *change) error {
		p, err := find(ctx, x.q, x.a, userID)
		if err != nil {
			return err
		}
		in := func(dept int64) int {
			return slices.IndexFunc(p.depts, func(m protocol.OrgMembership) bool { return m.DeptID == dept })
		}
		i := in(from)
		if i < 0 || from == to {
			return nil
		}
		src, _ := x.a.snap.Dept(from)
		dst, ok := x.a.snap.Dept(to)
		if !ok || !x.a.snap.Live(to) { // 检查请求之后部门被删了
			return notFound("部门不存在")
		}
		next := *p
		next.depts = slices.Clone(p.depts)
		next.depts[i].DeptID = to
		if err := x.a.mayWrite(p, "不能调整系统管理员或主部门不在你管理范围内的人员"); err != nil {
			return err
		}
		switch {
		case !x.a.sysadmin && !x.a.mayMove(p.depts, next.depts): // 检查请求之后管理范围变了
			return forbidden("只能在你管理的部门之间调整")
		case p.builtin():
			return fail(http.StatusForbidden, protocol.CodeAdminBuiltinAccount, "系统内置管理员的部门不能修改", nil)
		case in(to) >= 0:
			return conflict("此人已在目标部门")
		}
		return x.saveUser(ctx, p, &next, fmt.Sprintf("把 %s 从%s调到%s", p.label(), src.Name, dst.Name))
	})
}
