package httpapi

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// 内容安全策略（技术设计「页面安全」）。
const (
	// policyNone 给接口和下载用：即使被当作网页打开，也不执行、不加载任何东西。
	policyNone = "default-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	// policyRoot 给根证书下载页用：自带样式，没有脚本。
	policyRoot = "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	// PolicyPage 给聊天页和管理后台用：只加载本站的脚本和样式，禁止内联脚本。
	PolicyPage = "default-src 'none'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self'; img-src 'self' blob: data:; font-src 'self'; " +
		"connect-src 'self' blob:; worker-src 'self'; manifest-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
)

// secureHeaders 写每个响应都带的安全响应头；网页（internal/web）再把内容安全策略换成 PolicyPage。
func secureHeaders(c *gin.Context) {
	h := c.Writer.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin") // 从聊天里打开别的系统时，不把本页地址带过去
	h.Set("X-Frame-Options", "DENY")
	policy := policyNone
	if c.Request.URL.Path == "/ca" {
		policy = policyRoot
	}
	h.Set("Content-Security-Policy", policy)
}

// Secure 给不经过 NewRouter 的服务（80 端口的根证书下载页）加上同样的响应头、访问日志和收请求体的时限。
func Secure(next http.Handler) http.Handler { return secure(bodyTimeout, next) }

func secure(limit time.Duration, next http.Handler) http.Handler {
	r := newEngine(limit)
	r.NoRoute(func(c *gin.Context) {
		c.Status(http.StatusOK) // NoRoute 先设成了 404；由 next 自己决定
		next.ServeHTTP(c.Writer, c.Request)
	})
	return r
}
