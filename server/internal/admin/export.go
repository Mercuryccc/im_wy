package admin

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/httpapi"
	"im/server/internal/protocol"
	"im/server/internal/xlsx"
)

// 导出人员 Excel（docs/api/http/admin.md「POST /api/v1/admin/users/export」）。

const exportMaxRows = 5000

// workbook 是要下载的 Excel 文件。
type workbook struct {
	name   string
	sheets []xlsx.Sheet
}

func (w *workbook) write(c *gin.Context, status int) {
	c.Header("Content-Disposition", httpapi.Attachment(w.name))
	c.Header("Cache-Control", "no-store") // 有手机号、初始密码等个人信息
	c.Data(status, xlsx.MIME, xlsx.Write(w.sheets...))
}

var (
	sourceLabels = map[string]string{protocol.AdminSourceBuiltin: "系统内置", protocol.AdminSourceManual: "后台新建",
		protocol.AdminSourceImport: "Excel 导入", protocol.AdminSourceRegister: "自助注册"}
	stateLabels = map[string]string{protocol.AdminUserStateActive: "正常", protocol.AdminUserStateNotActivated: "待激活",
		protocol.AdminUserStateLocked: "锁定中", protocol.AdminUserStateDisabled: "已禁用"}
)

func (h *Handler) exportUsers(c *gin.Context, a *Actor) (int, any, error) {
	var req protocol.AdminUserExportRequest
	if err := bindJSON(c, &req); err != nil {
		return 0, nil, err
	}
	w, err := h.svc.ExportUsers(c.Request.Context(), a, req)
	return http.StatusOK, w, err
}

// ExportUsers 导出 req.UserIDs 这些人，没有给时导出符合筛选条件的；部门管理员只导出管理范围内的，范围外的略过。
func (s *Service) ExportUsers(ctx context.Context, a *Actor, req protocol.AdminUserExportRequest) (*workbook, error) {
	f := userFilter{DeptID: req.DeptID, DirectOnly: req.DirectOnly, State: req.State, Source: req.Source, Role: req.Role,
		JoinedFrom: req.JoinedFrom, JoinedTo: req.JoinedTo, Q: req.Q}
	if len(req.UserIDs) > 0 {
		f = userFilter{}
	}
	ps, err := s.filter(ctx, a, f)
	if err != nil {
		return nil, err
	}
	detail := asMap(f)
	if len(req.UserIDs) > 0 {
		ps = slices.DeleteFunc(ps, func(p *person) bool { return !slices.Contains(req.UserIDs, p.ID) })
		detail["user_ids"] = req.UserIDs
	}
	if len(ps) > exportMaxRows {
		return nil, fail(http.StatusBadRequest, protocol.CodeInvalidRequest, "一次最多导出 5000 人，请缩小范围", map[string]any{"max_rows": exportMaxRows})
	}
	now := s.now()
	rows := [][]string{{"姓名", "工号", "手机号", "邮箱", "入职日期", "部门", "职务", "账号来源", "状态", "最近登录"}}
	for _, p := range ps {
		var depts []string
		title, last := "", ""
		for i, m := range p.depts {
			d, _ := a.snap.Dept(m.DeptID)
			depts = append(depts, d.Name)
			if i == 0 {
				title = m.Title
			}
		}
		if p.LastLoginAt.Valid {
			last = p.LastLoginAt.Time.In(time.Local).Format("2006-01-02 15:04")
		}
		rows = append(rows, []string{p.DisplayName, p.Username, p.Phone, p.Email.String, p.joinedOn(), strings.Join(depts, "、"), title,
			sourceLabels[p.Source], stateLabels[p.state(now)], last})
	}
	detail["count"] = len(ps)
	s.record(ctx, a, entry{action: "admin.user.export", summary: fmt.Sprintf("导出人员 %d 人", len(ps)), detail: detail})
	return &workbook{"人员-" + now.In(time.Local).Format("20060102") + ".xlsx", []xlsx.Sheet{{Name: "人员", Rows: rows}}}, nil
}
