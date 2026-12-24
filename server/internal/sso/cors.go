package sso

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// cors 让没有后端的接入系统（OIDC 公开客户端）能从员工的浏览器里调换令牌、取用户信息这几个接口：
// 只给启用中的公开客户端登记的回跳地址所在的来源返回跨源响应头，别的网站一律没有。
// 不返回 Access-Control-Allow-Credentials：这几个接口不看 Cookie。
func (h *Handler) cors(c *gin.Context) {
	head := c.Writer.Header()
	head.Add("Vary", "Origin")
	if origin := c.GetHeader("Origin"); origin != "" {
		ok, err := h.svc.Apps.PublicOrigin(c.Request.Context(), origin)
		if err != nil {
			h.svc.Log.ErrorContext(c.Request.Context(), "查公开客户端的来源出错", "err", err)
		}
		if ok {
			head.Set("Access-Control-Allow-Origin", origin)
			if c.Request.Method == http.MethodOptions {
				head.Set("Access-Control-Allow-Methods", "GET, POST")
				head.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
				head.Set("Access-Control-Max-Age", "600")
			}
		}
	}
	if c.Request.Method == http.MethodOptions {
		c.AbortWithStatus(http.StatusNoContent)
	}
}
