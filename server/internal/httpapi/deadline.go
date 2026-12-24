package httpapi

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	bodyTimeout = 30 * time.Second
	// UploadTimeout 是传文件的接口（上传分块、头像、后台导入，最大 10 MB）收请求体的时限。
	UploadTimeout = 5 * time.Minute
)

// BodyWithin 让请求体要在 limit 之内收完，到时间断开；用在路由上可以改掉默认的 bodyTimeout。
// 只发一半请求体的连接，响应发出去之前 net/http 还要等剩下的，没有期限就一直占着。
// 没有请求体的不设：到时间后 net/http 会取消还在处理的请求。WebSocket 也属于这一种。
func BodyWithin(limit time.Duration) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.ContentLength != 0 {
			_ = http.NewResponseController(c.Writer).SetReadDeadline(time.Now().Add(limit)) // 只有测试用的 ResponseWriter 不支持
		}
	}
}
