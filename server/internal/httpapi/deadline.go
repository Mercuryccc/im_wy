package httpapi

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	bodyTimeout = 30 * time.Second
	// UploadTimeout 是传文件的接口（上传分块、头像、后台导入、开放接口上传文件，最大 100 MB）收请求体的时限。
	UploadTimeout = 5 * time.Minute
)

// 只发一部分请求头、或者连上以后一直不发请求的连接，到时间就关掉；不影响 WebSocket 和传输中的文件。
const (
	headerTimeout = 10 * time.Second
	idleTimeout   = 2 * time.Minute
)

// NewServer 返回带时限的 http.Server，地址和 TLS 由调用方填。`OPTIONS *` 也交给 h：net/http 自带的处理不经过我们的中间件，
// 只发一半请求体时会一直等。
func NewServer(h http.Handler) *http.Server {
	return &http.Server{Handler: h, ReadHeaderTimeout: headerTimeout, IdleTimeout: idleTimeout, DisableGeneralOptionsHandler: true}
}

// BodyWithin 让请求体要在 limit 之内收完，到时间断开；用在路由上可以改掉默认的 bodyTimeout。
// 只发一半请求体的连接，响应发出去之前 net/http 还要等剩下的，没有期限就一直占着。
// 没有请求体的不设：到时间后 net/http 会取消还在处理的请求。WebSocket 也属于这一种。
func BodyWithin(limit time.Duration) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.ContentLength != 0 {
			until := time.Now().Add(limit)
			_ = http.NewResponseController(c.Writer).SetReadDeadline(until) // 只有测试用的 ResponseWriter 不支持
			c.Set(ctxBodyUntil, until)
		}
	}
}
