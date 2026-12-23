package open

import (
	"log/slog"
	"net/http"
	"slices"
	"strconv"

	"github.com/gin-gonic/gin"

	"im/server/internal/httpapi"
	"im/server/internal/protocol"
)

// lookupMax 是一次最多查多少个应用、多少个机器人。
const lookupMax = 100

// Handler 是开放平台的 HTTP 层：只做参数绑定和响应，业务在 Service。
type Handler struct {
	svc          *Service
	requireLogin gin.HandlerFunc
}

// NewHandler 返回 Handler：requireLogin 是登录校验中间件（由 auth 提供）。
func NewHandler(svc *Service, requireLogin gin.HandlerFunc) *Handler {
	return &Handler{svc: svc, requireLogin: requireLogin}
}

// Register 挂上路由，传给 httpapi.NewRouter。
func (h *Handler) Register(r *gin.Engine) {
	r.GET("/api/v1/apps/lookup", h.requireLogin, h.lookup)
}

// lookup 按 ID 批量查应用和机器人的显示信息，任何已登录用户都能查。
func (h *Handler) lookup(c *gin.Context) {
	bad := map[string]string{}
	apps, robots := queryIDs(c, "app_ids", bad), queryIDs(c, "robot_ids", bad)
	if len(apps)+len(robots)+len(bad) == 0 {
		bad["app_ids"], bad["robot_ids"] = "required", "required"
	}
	if len(bad) > 0 {
		httpapi.WriteError(c, http.StatusBadRequest, protocol.Error{Code: protocol.CodeInvalidRequest, Msg: "请求参数不对",
			Details: map[string]any{"fields": bad}})
		return
	}
	list, err := h.svc.Profiles(c.Request.Context(), apps)
	if err != nil {
		slog.ErrorContext(c.Request.Context(), "查应用信息失败", "err", err)
		httpapi.WriteError(c, http.StatusInternalServerError, protocol.Error{Code: protocol.CodeInternal, Msg: "服务器出错了，请稍后再试"})
		return
	}
	c.JSON(http.StatusOK, protocol.OpenLookupResponse{Apps: list, Robots: []protocol.RobotProfile{}}) // 群机器人还没有实现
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
