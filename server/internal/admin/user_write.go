package admin

import (
	"context"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/protocol"
)

// 新建人员（docs/api/http/admin.md「POST /api/v1/admin/users」）。

func (h *Handler) createUser(c *gin.Context, a *Actor) (int, any, error) {
	var req protocol.AdminUserCreateRequest
	if err := bindJSON(c, &req); err != nil {
		return 0, nil, err
	}
	resp, err := h.svc.CreateUser(c.Request.Context(), a, req)
	return http.StatusCreated, resp, err
}

// CreateUser 新建人员，返回一次性的初始密码；库里只存哈希。
func (s *Service) CreateUser(ctx context.Context, a *Actor, req protocol.AdminUserCreateRequest) (*protocol.AdminUserCreateResponse, error) {
	n := newUser{name: strings.TrimSpace(req.DisplayName), no: strings.TrimSpace(req.EmployeeNo), phone: req.Phone,
		email: normEmail(req.Email), joinedOn: req.JoinedOn, office: strings.TrimSpace(req.Office), source: protocol.AdminSourceManual}
	check := func(a *Actor) (err error) {
		fields := map[string]string{}
		checkText(fields, "display_name", n.name)
		checkEmployeeNo(fields, n.no)
		checkPhone(fields, n.phone)
		checkEmail(fields, n.email)
		checkDate(fields, "joined_on", n.joinedOn)
		checkOffice(fields, n.office)
		var why string
		if n.depts, why = checkDepts(a.snap, req.Depts, 0); why != "" {
			fields["depts"] = why
		}
		if len(fields) > 0 {
			return invalidFields(fields)
		}
		for _, m := range n.depts {
			if !a.inScope(m.DeptID) {
				return forbidden("只能把人员建在你管理的部门里", "depts")
			}
		}
		return nil
	}
	if err := check(a); err != nil { // 先查一遍，免得白算密码哈希；事务里再查
		return nil, err
	}
	password, mustChange, err := s.initialPassword(ctx, &n.passwordHash)
	if err != nil {
		return nil, err
	}
	n.mustChange = mustChange
	var id int64
	err = s.change(ctx, a, anyAdmin, func(x *change) error {
		if err := check(x.a); err != nil {
			return err
		}
		all, err := people(ctx, x.q, x.a.snap, 0)
		if err != nil {
			return err
		}
		if err := x.checkUsername(ctx, all, n.no, 0); err != nil {
			return err
		}
		if err := x.checkUnique(all, n.phone, n.email, 0); err != nil {
			return err
		}
		if id, err = x.insertUser(ctx, n); err != nil {
			return err
		}
		label := userLabel(n.name, n.no)
		x.log(entry{action: "admin.user.create", target: userTarget(id), label: label, summary: "新建人员 " + label,
			detail: map[string]any{"employee_no": n.no, "display_name": n.name, "depts": n.depts}})
		return nil
	})
	if err != nil {
		return nil, err
	}
	u, err := s.reread(ctx, id)
	if err != nil {
		return nil, err
	}
	return &protocol.AdminUserCreateResponse{User: *u, InitialPassword: password}, nil
}

// initialPassword 生成随机初始密码并算出哈希；mustChange 表示首次登录必须先改密。
func (s *Service) initialPassword(ctx context.Context, hash *string) (password string, mustChange bool, err error) {
	p, err := s.settings.LoginSettings(ctx)
	if err != nil {
		return "", false, err
	}
	password = auth.InitialPassword(p.Password)
	*hash, err = s.accounts.HashPassword(password)
	return password, p.Password.ForceChangeAfterReset, err
}

// reread 返回提交后的人员对象。
func (s *Service) reread(ctx context.Context, userID int64) (*protocol.AdminUser, error) {
	snap, err := s.org.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	ps, err := people(ctx, s.q, snap, userID)
	if err != nil {
		return nil, err
	}
	if len(ps) == 0 {
		return nil, notFound("人员不存在")
	}
	v := ps[0].view(s.now())
	return &v, nil
}
