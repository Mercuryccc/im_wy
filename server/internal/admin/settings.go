package admin

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"im/server/internal/auth"
	"im/server/internal/protocol"
	"im/server/internal/settings"
)

// 系统参数（docs/api/http/admin.md「登录限制与密码策略」「消息与文件设置」）。

func (h *Handler) loginSettings(c *gin.Context, _ *Actor) (int, any, error) {
	v, err := h.svc.settings.LoginSettings(c.Request.Context())
	return http.StatusOK, protocol.AdminLoginSettingsResponse{Settings: v, Defaults: auth.DefaultLoginSettings()}, err
}

func (h *Handler) messageSettings(c *gin.Context, _ *Actor) (int, any, error) {
	v, err := h.svc.settings.MessageSettings(c.Request.Context())
	return http.StatusOK, protocol.AdminMessageSettingsResponse{Settings: v, Defaults: settings.DefaultMessages()}, err
}
