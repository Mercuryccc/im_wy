// Package httpapi 组装 Gin 路由。
//
// Gin 只用在 HTTP 这一层：handler 只做参数绑定、校验和权限检查，
// gin.Context 不传进业务层；各业务模块的路由在各自的交付项里注册进来。
package httpapi

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
	"im/server/internal/version"
)

// HealthResponse 是 GET /healthz 的响应。
type HealthResponse struct {
	Status  string `json:"status"`
	Version string `json:"version"`
}

// NewRouter 返回 im-server 的 HTTP 处理器。
// register 是各模块挂路由的函数，按顺序调用；同一路径只能由一个模块注册。
func NewRouter(register ...func(*gin.Engine)) *gin.Engine { return newRouter(bodyTimeout, register...) }

// newEngine 返回带上每个服务都要的几层的 Engine：访问日志、崩溃处理、安全响应头、收请求体的时限。
func newEngine(limit time.Duration) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.RedirectTrailingSlash = false // 它的跳转不经过下面几层
	// 服务前面没有反向代理（技术设计「关键取舍」：不另设 Nginx），来源 IP 只取连接的对端地址，
	// 不信任 X-Forwarded-For 等请求头，免得登录的允许网段、操作日志里的 IP 被伪造。
	if err := r.SetTrustedProxies(nil); err != nil {
		panic(err) // nil 不会出错
	}
	r.Use(accessLog, gin.CustomRecoveryWithWriter(nil, recovered), secureHeaders, BodyWithin(limit))
	return r
}

func newRouter(limit time.Duration, register ...func(*gin.Engine)) *gin.Engine {
	r := newEngine(limit)
	r.Use(noStore, crossOrigin)

	r.GET("/healthz", func(c *gin.Context) {
		Quiet(c)
		c.JSON(http.StatusOK, HealthResponse{Status: "ok", Version: version.Version})
	})

	for _, fn := range register {
		fn(r)
	}

	r.NoRoute(func(c *gin.Context) {
		WriteError(c, http.StatusNotFound, protocol.Error{
			Code: protocol.CodeNotFound,
			Msg:  "接口不存在",
		})
	})
	return r
}

// noStore 让接口的响应默认不被浏览器缓存；能缓存的（头像、应用图标、安装包）由各自的处理函数改掉。
func noStore(c *gin.Context) {
	if strings.HasPrefix(c.Request.URL.Path, "/api/") {
		c.Header("Cache-Control", "no-store")
	}
}

// WriteError 按 docs/api/README.md 的约定写失败响应：HTTP 状态 + {"err": {...}}。
func WriteError(c *gin.Context, status int, e protocol.Error) {
	c.AbortWithStatusJSON(status, protocol.ErrorBody{Err: e})
}
