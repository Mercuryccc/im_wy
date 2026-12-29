package httpapi

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	bodyTimeout = 30 * time.Second
	// UploadTimeout 是传文件的接口（上传分块、头像、后台导入、开放接口上传文件，最大 100 MB）收请求体的时限。
	UploadTimeout = 5 * time.Minute
	// jsonTimeout 是发出一个 JSON 响应的时限，从开始写的时候算起。
	jsonTimeout = time.Minute
)

// 只发一部分请求头、或者连上以后一直不发请求的连接，到时间就关掉；不影响 WebSocket 和传输中的文件。
const (
	headerTimeout = 10 * time.Second
	idleTimeout   = 2 * time.Minute
	// headerMax 是请求行和请求头合起来的上限，默认的 1 MB 太宽。最长的是登录授权地址：各参数都到上限、全部写成 %XX 时约 68 KB。
	headerMax = 96 << 10
)

// NewServer 返回带时限的 http.Server，地址和 TLS 由调用方填。`OPTIONS *` 也交给 h：net/http 自带的处理不经过我们的中间件，
// 只发一半请求体时会一直等。
func NewServer(h http.Handler) *http.Server { return newServer(h, jsonTimeout) }

// newServer 的 stall 是 HTTP/2 连接上有内容要发、对方却一个字节都不收时，最多等多久断开整条连接。HTTP/2 的写期限只管一个请求，
// 到时间要通知对方，这时通知也发不出去，处理函数一直不返回，所以只靠 jsonWithin 不够。
// 它对 HTTP/2 上的下载也有效：电脑休眠等原因超过 1 分钟什么都收不了时，下载会断开，客户端按断点续传；收得慢的不会断。
//
// DisableClientPriority：不按客户端标的优先级发，几个响应轮流发。浏览器把点链接的下载标成最高，按它来的话，下载大文件时接口都会变慢。
func newServer(h http.Handler, stall time.Duration) *http.Server {
	return &http.Server{Handler: h, ReadHeaderTimeout: headerTimeout, IdleTimeout: idleTimeout, MaxHeaderBytes: headerMax, DisableGeneralOptionsHandler: true,
		DisableClientPriority: true, HTTP2: &http.HTTP2Config{WriteByteTimeout: stall}}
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

// jsonWithin 让 JSON 响应要在 limit 之内发完，到时间写出错、断开：对方不读的话，整个响应和请求用到的内容都一直留在内存里。
// 别的响应（下载、导出、网页、WebSocket）不设。net/http 在每个请求结束时清掉期限，不影响同一个连接后面的请求。
func jsonWithin(limit time.Duration) gin.HandlerFunc {
	return func(c *gin.Context) { c.Writer = &jsonWriter{ResponseWriter: c.Writer, limit: limit} }
}

type jsonWriter struct {
	gin.ResponseWriter
	limit time.Duration
	begun bool
}

// Unwrap 给 http.ResponseController 用。
func (w *jsonWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *jsonWriter) begin() {
	if !w.begun && strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
		_ = http.NewResponseController(w.ResponseWriter).SetWriteDeadline(time.Now().Add(w.limit)) // 只有测试用的 ResponseWriter 不支持
	}
	w.begun = true
}

func (w *jsonWriter) Write(b []byte) (int, error) {
	w.begin()
	return w.ResponseWriter.Write(b)
}

func (w *jsonWriter) WriteString(s string) (int, error) {
	w.begin()
	return w.ResponseWriter.WriteString(s)
}
