package httpapi

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

// desktopOrigin 是桌面端页面的来源：Tauri 从安装包里加载页面，跨源访问服务器。
const desktopOrigin = "http://tauri.localhost"

// crossOrigin 只给桌面端的页面返回跨源响应头，别的来源一律没有，浏览器会拦下它们的请求。
//
// 不用通配，也不照抄请求里的 Origin：否则员工打开的任何网页都能从他的浏览器里探测、调用内网接口。
// 也不返回 Access-Control-Allow-Credentials：桌面端的令牌在请求头和请求体里，不需要 Cookie；
// 就算有人在本机冒充 tauri.localhost 的页面，也用不了浏览器里的登录 Cookie。
func crossOrigin(c *gin.Context) {
	if p := c.Request.URL.Path; !strings.HasPrefix(p, "/api/") && p != "/readyz" { // 桌面端登录前用 /readyz 探测服务器
		return
	}
	h := c.Writer.Header()
	h.Add("Vary", "Origin") // 可缓存的响应（头像等）不能拿给另一个来源用
	if c.GetHeader("Origin") != desktopOrigin {
		return
	}
	h.Set("Access-Control-Allow-Origin", desktopOrigin)
	h.Set("Access-Control-Expose-Headers", "Content-Range, Retry-After") // 分段下载时读文件的总大小；限频时读要等多久
	if c.Request.Method == http.MethodOptions && c.GetHeader("Access-Control-Request-Method") != "" {
		h.Set("Access-Control-Allow-Methods", "GET, HEAD, POST, PUT, PATCH, DELETE")
		h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Range, If-Range, "+protocol.UploadChunkSHA256Header)
		h.Set("Access-Control-Max-Age", "7200") // 浏览器自己的上限也是 2 小时
		c.AbortWithStatus(http.StatusNoContent)
	}
}
