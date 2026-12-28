package admin

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"im/server/internal/httpapi"
	"im/server/internal/protocol"
	"im/server/internal/ratelimit"
)

const (
	prefix       = "/api/v1/admin"
	maxBodyBytes = 256 << 10 // JSON 请求体上限
)

// 频率限制（docs/api/http/admin.md「频率限制」），按用户计数。
var limitAdmin = ratelimit.PerMinute("admin", 120)

// 另外还要单独计数的接口。
var limitRoutes = map[string]ratelimit.Rule{
	"POST /users/export": ratelimit.PerMinute("admin_export", 5),
	"POST /import":       ratelimit.PerMinute("admin_import", 5),
}

// Handler 是 /api/v1/admin 的 HTTP 层：查权限、绑定参数和响应，业务在 Service。
type Handler struct {
	svc          *Service
	requireLogin gin.HandlerFunc
	who          func(*gin.Context) (userID int64, deviceID string)
	rl           *ratelimit.Limiter
	log          *slog.Logger
}

// NewHandler 返回 Handler：requireLogin 是登录校验中间件，who 从请求上下文取当前用户和终端（都由 auth 提供）。
func NewHandler(svc *Service, requireLogin gin.HandlerFunc, who func(*gin.Context) (int64, string)) *Handler {
	return &Handler{svc: svc, requireLogin: requireLogin, who: who, log: svc.log}
}

// SetLimiter 接上频率限制；不接时不限频。
func (h *Handler) SetLimiter(rl *ratelimit.Limiter) { h.rl = rl }

// 谁能调一个接口。
type need int

const (
	sysOnly  need = iota // 只有系统管理员
	anyAdmin             // 系统管理员和部门管理员；部门管理员还要在 Service 里按管理范围判断
)

type route struct {
	method, path string
	need         need
	fn           func(c *gin.Context, a *Actor) (int, any, error)
}

// routes 是本模块的全部接口。测试按它检查每个接口的权限。
func (h *Handler) routes() []route {
	return []route{
		{"GET", "/users", anyAdmin, h.listUsers},
		{"POST", "/users", anyAdmin, h.createUser},
		{"GET", "/users/:user_id", anyAdmin, h.getUser},
		{"PATCH", "/users/:user_id", anyAdmin, h.updateUser},
		{"POST", "/users/:user_id/disable", anyAdmin, h.disableUser},
		{"POST", "/users/:user_id/enable", anyAdmin, h.enableUser},
		{"POST", "/users/:user_id/reset-password", anyAdmin, h.resetPassword},
		{"POST", "/users/:user_id/unlock", sysOnly, h.unlockUser},
		{"POST", "/users/batch", anyAdmin, h.batchUsers},
		{"POST", "/users/export", anyAdmin, h.exportUsers},
		{"GET", "/locked-users", sysOnly, h.lockedUsers},
		{"GET", "/user-search", anyAdmin, h.searchUsers},
		{"GET", "/roles", sysOnly, h.listRoles},
		{"PUT", "/users/:user_id/roles", sysOnly, h.setRoles},
		{"GET", "/depts", anyAdmin, h.listDepts},
		{"POST", "/depts", sysOnly, h.createDept},
		{"PATCH", "/depts/:dept_id", sysOnly, h.updateDept},
		{"DELETE", "/depts/:dept_id", sysOnly, h.deleteDept},
		{"POST", "/depts/sort", sysOnly, h.sortDepts},
		{"PUT", "/depts/:dept_id/admins", sysOnly, h.setDeptAdmins},
		{"GET", "/import/template", sysOnly, h.importTemplate},
		{"POST", "/import", sysOnly, h.uploadImport},
		{"GET", "/import/:import_id", sysOnly, h.getImport},
		{"GET", "/import/:import_id/issues", sysOnly, h.importIssues},
		{"POST", "/import/:import_id/confirm", sysOnly, h.confirmImport},
		{"GET", "/import/:import_id/passwords", sysOnly, h.importPasswords},
		{"GET", "/registrations", anyAdmin, h.listRegs},
		{"POST", "/registrations/:reg_id/approve", anyAdmin, h.approveReg},
		{"POST", "/registrations/:reg_id/reject", anyAdmin, h.rejectReg},
		{"GET", "/visibility/rules", sysOnly, h.listRules},
		{"POST", "/visibility/rules", sysOnly, h.createRule},
		{"PATCH", "/visibility/rules/:rule_id", sysOnly, h.updateRule},
		{"DELETE", "/visibility/rules/:rule_id", sysOnly, h.deleteRule},
		{"GET", "/visibility/preview", sysOnly, h.previewVisibility},
		{"GET", "/visibility/fields", sysOnly, h.fields},
		{"PUT", "/visibility/fields", sysOnly, h.setFields},
		{"GET", "/devices", sysOnly, h.listDevices},
		{"POST", "/devices/:device_id/kick", sysOnly, h.kickDevice},
		{"POST", "/devices/:device_id/wipe", sysOnly, h.wipeDevice},
		{"GET", "/settings/login", sysOnly, h.loginSettings},
		{"PUT", "/settings/login", sysOnly, h.setLoginSettings},
		{"GET", "/settings/messages", sysOnly, h.messageSettings},
		{"PUT", "/settings/messages", sysOnly, h.setMessageSettings},
		{"GET", "/retention/preview", sysOnly, h.retentionPreview},
	}
}

// Register 挂上路由，传给 httpapi.NewRouter。
func (h *Handler) Register(r *gin.Engine) {
	byUser := func(c *gin.Context) string { id, _ := h.who(c); return strconv.FormatInt(id, 10) }
	g := r.Group(prefix, h.requireLogin, h.rl.By(limitAdmin, byUser))
	for _, rt := range h.routes() {
		if rule, ok := limitRoutes[rt.method+" "+rt.path]; ok {
			g.Handle(rt.method, rt.path, h.rl.By(rule, byUser), h.handle(rt))
			continue
		}
		g.Handle(rt.method, rt.path, h.handle(rt))
	}
}

// handle 读出角色和管理范围，权限够时才执行 rt.fn。被拒绝的（403 forbidden）写一条 admin.denied。
func (h *Handler) handle(rt route) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		userID, deviceID := h.who(c)
		a := &Actor{UserID: userID, DeviceID: deviceID, IP: c.ClientIP()}
		status, body, err := 0, any(nil), h.svc.authorize(ctx, a, rt.need)
		if err == nil {
			status, body, err = rt.fn(c, a)
		}
		switch {
		case err != nil:
			h.fail(c, a, err)
		case body == nil:
			c.Status(status)
		default:
			if w, ok := body.(*workbook); ok {
				w.write(c, status)
				return
			}
			c.JSON(status, body)
		}
	}
}

// fail 写出错误。被拒绝的（403 forbidden）写一条 admin.denied。
func (h *Handler) fail(c *gin.Context, a *Actor, err error) {
	ctx := c.Request.Context()
	var e *Error
	if !errors.As(err, &e) {
		if httpapi.ClientGone(c, err) {
			return
		}
		h.log.ErrorContext(ctx, "admin request failed", "path", c.FullPath(), "err", err)
		httpapi.WriteError(c, http.StatusInternalServerError, protocol.Error{Code: protocol.CodeInternal, Msg: "服务器出错了，请稍后再试"})
		return
	}
	if e.Body.Code == protocol.CodeForbidden {
		h.svc.recordDenied(ctx, a, c.Request.Method, c.Request.URL.Path)
	}
	httpapi.WriteError(c, e.Status, e.Body)
}

// SysadminOnly 是别的模块挂 /api/v1/admin 下只给系统管理员的接口时用的中间件，在登录校验之后：频率限制和角色检查同本模块的接口。
func (h *Handler) SysadminOnly() []gin.HandlerFunc {
	byUser := func(c *gin.Context) string { id, _ := h.who(c); return strconv.FormatInt(id, 10) }
	return []gin.HandlerFunc{h.requireLogin, h.rl.By(limitAdmin, byUser), func(c *gin.Context) {
		userID, deviceID := h.who(c)
		a := &Actor{UserID: userID, DeviceID: deviceID, IP: c.ClientIP()}
		if err := h.svc.authorize(c.Request.Context(), a, sysOnly); err != nil {
			h.fail(c, a, err) // 写出错误时已经中止
		}
	}}
}

// bindQuery 解析查询参数。
func bindQuery(c *gin.Context, v any) error {
	if c.ShouldBindQuery(v) != nil {
		return invalid("query", "invalid")
	}
	return nil
}

// bindJSON 解析 JSON 请求体；忽略未知字段（docs/api/README.md「请求与响应」）。没有请求体时 v 保持零值。
func bindJSON(c *gin.Context, v any) error {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxBodyBytes))
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		return fail(http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge, "请求内容太大", nil)
	case err != nil:
		return invalid("body", "unreadable")
	case len(body) > 0 && json.Unmarshal(body, v) != nil:
		return invalid("body", "invalid_json")
	}
	return nil
}
