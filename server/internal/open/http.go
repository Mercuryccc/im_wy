package open

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/httpapi"
	"im/server/internal/protocol"
	"im/server/internal/ratelimit"
)

const (
	lookupMax    = 100       // 一次最多查多少个应用、多少个机器人
	maxBodyBytes = 256 << 10 // JSON 请求体上限
)

// Handler 是开放平台的 HTTP 层：只做参数绑定和响应，业务在 Service。
type Handler struct {
	svc          *Service
	requireLogin gin.HandlerFunc
	sysadmin     []gin.HandlerFunc
	user         func(*gin.Context) int64
	rl           *ratelimit.Limiter
}

// limitRobot 是群主、群管理员添加、修改机器人的频率限制，几个接口共用一个计数。
var limitRobot = ratelimit.PerMinute("robot.manage", 30)

const robotConcurrency = 6 // 每人同时改机器人的请求：每个占一条数据库连接，同一个群的还要排队

// SetLimiter 接上频率限制；不接时不限频。
func (h *Handler) SetLimiter(rl *ratelimit.Limiter) { h.rl = rl }

// NewHandler 返回 Handler：requireLogin 是登录校验中间件，user 从请求上下文取当前用户 ID（都由 auth 提供）；sysadmin 只放行系统管理员
// （admin.Handler.SysadminOnly）。
func NewHandler(svc *Service, requireLogin gin.HandlerFunc, sysadmin []gin.HandlerFunc, user func(*gin.Context) int64) *Handler {
	return &Handler{svc: svc, requireLogin: requireLogin, sysadmin: sysadmin, user: user}
}

// Register 挂上路由，传给 httpapi.NewRouter。
func (h *Handler) Register(r *gin.Engine) {
	r.GET("/api/v1/apps/lookup", h.requireLogin, h.handle(http.StatusOK, h.lookup))
	r.GET("/api/v1/apps/:id/icon", h.icon) // 不用登录：统一登录页在登录前就要显示
	h.openAPI(r, http.MethodPost, "/auth/token", "", "open.token.issue", protocol.OpenCallEventToken, "换访问令牌", h.svc.issueToken)
	h.openAPI(r, http.MethodPost, "/messages", protocol.OpenScopeMsgSend, "open.message.send", protocol.OpenCallEventSend, "发消息", h.svc.send)
	h.openAPI(r, http.MethodPost, "/messages/:id/recall", protocol.OpenScopeMsgSend, "open.message.recall", protocol.OpenCallEventRecall, "撤回消息", h.svc.recall)
	h.openAPI(r, http.MethodPut, "/cards/:id", protocol.OpenScopeMsgSend, "open.card.update", protocol.OpenCallEventCardUpdate, "更新卡片", h.svc.updateCard)
	for path, api := range map[string]struct {
		what string
		fn   func(*call) (int, any, error)
	}{"departments": {"部门", h.svc.contactDepts}, "users": {"人员", h.svc.contactUsers}, "users/:id": {"人员", h.svc.contactUser}} {
		h.openAPI(r, http.MethodGet, "/contacts/"+path, protocol.OpenScopeContactRead, "open.contact.read", protocol.OpenCallEventContactRead, "读取通讯录 · "+api.what, api.fn)
	}
	h.openAPI(r, http.MethodPost, "/contacts/users/resolve", protocol.OpenScopeContactRead, "open.contact.resolve", protocol.OpenCallEventContactResolve,
		"按工号等换 user_id", h.svc.contactResolve)
	h.openAPI(r, http.MethodPost, "/files", protocol.OpenScopeFileUpload, "open.file.upload", protocol.OpenCallEventFileUpload, "上传文件", h.svc.uploadFile)
	h.registerRobots(r)
	h.registerHook(r)
	g := r.Group("/api/v1/admin/apps", h.sysadmin...)
	g.GET("", h.handle(http.StatusOK, func(c *gin.Context, _ Actor) (any, error) { return h.svc.Apps(c.Request.Context()) }))
	g.POST("", h.handle(http.StatusCreated, func(c *gin.Context, a Actor) (any, error) {
		var req protocol.OpenAppCreateRequest
		if err := bindJSON(c, &req); err != nil {
			return nil, err
		}
		return h.svc.Create(c.Request.Context(), a, req)
	}))
	g.GET("/group-options", h.handle(http.StatusOK, func(c *gin.Context, _ Actor) (any, error) {
		var q protocol.OpenGroupOptionsQuery
		if c.ShouldBindQuery(&q) != nil {
			return nil, invalidFields(map[string]string{"limit": "invalid"})
		}
		return h.svc.GroupOptions(c.Request.Context(), q)
	}))
	g.GET("/calls", h.handle(http.StatusOK, func(c *gin.Context, a Actor) (any, error) {
		var q protocol.OpenCallsQuery
		if c.ShouldBindQuery(&q) != nil {
			return nil, invalidFields(map[string]string{"query": "invalid"})
		}
		return h.svc.Calls(c.Request.Context(), a, q)
	}))
	g.POST("/calls/:id/retry", h.handle(http.StatusOK, func(c *gin.Context, a Actor) (any, error) { return h.svc.RetryCall(c.Request.Context(), a, pathID(c)) }))
	g.GET("/:id", h.handle(http.StatusOK, func(c *gin.Context, _ Actor) (any, error) { return h.svc.App(c.Request.Context(), pathID(c)) }))
	g.PATCH("/:id", h.handle(http.StatusOK, func(c *gin.Context, a Actor) (any, error) {
		var req protocol.OpenAppUpdateRequest
		if err := bindJSON(c, &req); err != nil {
			return nil, err
		}
		return h.svc.Update(c.Request.Context(), a, pathID(c), req)
	}))
	g.POST("/:id/disable", h.handle(http.StatusOK, func(c *gin.Context, a Actor) (any, error) {
		return h.svc.SetEnabled(c.Request.Context(), a, pathID(c), false)
	}))
	g.POST("/:id/enable", h.handle(http.StatusOK, func(c *gin.Context, a Actor) (any, error) {
		return h.svc.SetEnabled(c.Request.Context(), a, pathID(c), true)
	}))
	g.POST("/:id/rotate-secret", h.handle(http.StatusOK, func(c *gin.Context, a Actor) (any, error) {
		return h.svc.Rotate(c.Request.Context(), a, pathID(c))
	}))
	g.PUT("/:id/icon", h.handle(http.StatusOK, func(c *gin.Context, a Actor) (any, error) {
		data, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, iconMaxSize))
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, fail(http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge, "图标不能超过 256 KB", nil)
		} else if err != nil {
			return nil, invalidFields(map[string]string{"body": "unreadable"})
		}
		return h.svc.PutIcon(c.Request.Context(), a, pathID(c), c.ContentType(), data)
	}))
	g.DELETE("/:id/icon", h.handle(http.StatusNoContent, func(c *gin.Context, a Actor) (any, error) {
		return nil, h.svc.DeleteIcon(c.Request.Context(), a, pathID(c))
	}))
}

// registerRobots 挂上群机器人的管理接口。
func (h *Handler) registerRobots(r *gin.Engine) {
	g := r.Group("/api/v1/admin/robots", h.sysadmin...)
	g.GET("/settings", h.handle(http.StatusOK, func(c *gin.Context, _ Actor) (any, error) { return h.svc.RobotSettings(c.Request.Context()) }))
	g.PUT("/settings", h.handle(http.StatusOK, func(c *gin.Context, a Actor) (any, error) {
		var req protocol.RobotSettings
		if err := bindJSON(c, &req); err != nil {
			return nil, err
		}
		return h.svc.SetRobotSettings(c.Request.Context(), a, req)
	}))
	g.GET("", h.handle(http.StatusOK, func(c *gin.Context, _ Actor) (any, error) {
		var q protocol.RobotAdminListQuery
		if err := c.ShouldBindQuery(&q); err != nil {
			return nil, invalidFields(map[string]string{"query": "invalid"})
		}
		return h.svc.AdminRobots(c.Request.Context(), q)
	}))
	for path, on := range map[string]bool{"/:robot_id/disable": false, "/:robot_id/enable": true} {
		g.POST(path, h.handle(http.StatusOK, func(c *gin.Context, a Actor) (any, error) {
			return h.svc.AdminEnableRobot(c.Request.Context(), a, paramID(c, "robot_id"), on)
		}))
	}
	r.GET("/api/v1/convs/:conv_id/robots", h.requireLogin, h.handle(http.StatusOK, func(c *gin.Context, a Actor) (any, error) {
		return h.svc.Robots(c.Request.Context(), a, paramID(c, "conv_id"))
	}))
	byUser := func(c *gin.Context) string { return strconv.FormatInt(h.user(c), 10) }
	g = r.Group("/api/v1/convs/:conv_id/robots", h.requireLogin, h.rl.By(limitRobot, byUser), h.rl.ConcurrentBy("robot.manage", robotConcurrency, time.Minute, byUser))
	g.POST("", h.handle(http.StatusCreated, func(c *gin.Context, a Actor) (any, error) {
		var req protocol.RobotCreateRequest
		if err := bindJSON(c, &req); err != nil {
			return nil, err
		}
		return h.svc.CreateRobot(c.Request.Context(), a, paramID(c, "conv_id"), baseURL(c), req)
	}))
	robot := func(method, path string, fn func(c *gin.Context, a Actor, conv, id int64) (any, error)) {
		g.Handle(method, "/:robot_id"+path, h.handle(http.StatusOK, func(c *gin.Context, a Actor) (any, error) {
			return fn(c, a, paramID(c, "conv_id"), paramID(c, "robot_id"))
		}))
	}
	robot(http.MethodPatch, "", func(c *gin.Context, a Actor, conv, id int64) (any, error) {
		var req protocol.RobotUpdateRequest
		if err := bindJSON(c, &req); err != nil {
			return nil, err
		}
		return h.svc.UpdateRobot(c.Request.Context(), a, conv, id, req)
	})
	robot(http.MethodPost, "/disable", func(c *gin.Context, a Actor, conv, id int64) (any, error) {
		return h.svc.EnableRobot(c.Request.Context(), a, conv, id, false)
	})
	robot(http.MethodPost, "/enable", func(c *gin.Context, a Actor, conv, id int64) (any, error) {
		return h.svc.EnableRobot(c.Request.Context(), a, conv, id, true)
	})
	robot(http.MethodPost, "/reset-key", func(c *gin.Context, a Actor, conv, id int64) (any, error) {
		return h.svc.ResetRobotKey(c.Request.Context(), a, conv, id, baseURL(c))
	})
	robot(http.MethodPost, "/reset-sign-secret", func(c *gin.Context, a Actor, conv, id int64) (any, error) {
		return h.svc.ResetRobotSign(c.Request.Context(), a, conv, id)
	})
	g.DELETE("/:robot_id", h.handle(http.StatusNoContent, func(c *gin.Context, a Actor) (any, error) {
		return nil, h.svc.DeleteRobot(c.Request.Context(), a, paramID(c, "conv_id"), paramID(c, "robot_id"))
	}))
}

// baseURL 是客户端访问本服务器用的地址，Webhook 地址按它给。
func baseURL(c *gin.Context) string {
	if c.Request.TLS == nil { // 只有本机开发时不走 HTTPS
		return "http://" + c.Request.Host
	}
	return "https://" + c.Request.Host
}

// handle 调用 fn，写出结果或错误。
func (h *Handler) handle(status int, fn func(c *gin.Context, a Actor) (any, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		body, err := fn(c, Actor{UserID: h.user(c), IP: c.ClientIP()})
		switch {
		case err != nil:
			writeError(c, err)
		case status == http.StatusNoContent:
			c.Status(status)
		default:
			c.JSON(status, body)
		}
	}
}

func writeError(c *gin.Context, err error) {
	var e *Error
	if errors.As(err, &e) {
		httpapi.WriteError(c, e.Status, e.Body)
		return
	}
	if httpapi.ClientGone(c, err) {
		return
	}
	slog.ErrorContext(c.Request.Context(), "open request failed", "path", c.FullPath(), "err", err)
	httpapi.WriteError(c, http.StatusInternalServerError, protocol.Error{Code: protocol.CodeInternal, Msg: "服务器出错了，请稍后再试"})
}

// icon 返回应用图标；地址里带版本号，换了图标地址就变，所以可以缓存。
func (h *Handler) icon(c *gin.Context) {
	data, err := h.svc.Icon(c.Request.Context(), pathID(c))
	if err != nil {
		writeError(c, err)
		return
	}
	c.Header("Cache-Control", "public, max-age=86400")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "image/png", data)
}

// pathID 取路径里的应用 ID。
func pathID(c *gin.Context) int64 { return paramID(c, "id") }

// paramID 取路径里的 ID；不是数字时为 0，按不存在处理。
func paramID(c *gin.Context, name string) int64 {
	id, _ := strconv.ParseInt(c.Param(name), 10, 64)
	return id
}

// bindJSON 解析 JSON 请求体，忽略未知字段。
func bindJSON(c *gin.Context, v any) error {
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxBodyBytes))
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		return fail(http.StatusRequestEntityTooLarge, protocol.CodePayloadTooLarge, "请求内容太大", nil)
	case err != nil || json.Unmarshal(body, v) != nil:
		return invalidFields(map[string]string{"body": "invalid_json"})
	}
	return nil
}

// lookup 按 ID 批量查应用和机器人的显示信息，任何已登录用户都能查。
func (h *Handler) lookup(c *gin.Context, who Actor) (any, error) {
	bad := map[string]string{}
	apps, robots := queryIDs(c, "app_ids", bad), queryIDs(c, "robot_ids", bad)
	if len(apps)+len(robots)+len(bad) == 0 {
		bad["app_ids"], bad["robot_ids"] = "required", "required"
	}
	if len(bad) > 0 {
		return nil, invalidFields(bad)
	}
	list, err := h.svc.Profiles(c.Request.Context(), apps)
	if err != nil {
		return nil, err
	}
	bots, err := h.svc.RobotProfiles(c.Request.Context(), who.UserID, robots)
	return protocol.OpenLookupResponse{Apps: list, Robots: bots}, err
}

// queryIDs 取重复传的 ID 参数，去掉重复的；不对时记进 bad。
func queryIDs(c *gin.Context, name string, bad map[string]string) (ids []int64) {
	vals := c.QueryArray(name)
	if len(vals) > lookupMax {
		bad[name] = "too_many"
		return nil
	}
	for _, v := range vals {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			bad[name] = "invalid"
			return nil
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}
