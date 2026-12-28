package httpapi

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

const (
	ctxUser  = "httpapi.user"
	ctxQuiet = "httpapi.quiet"
)

// SetUser 记下发请求的用户，写进访问日志；由登录检查调用。
func SetUser(c *gin.Context, id int64) { c.Set(ctxUser, id) }

// Quiet 用在请求很多、成功了没有必要记的地方（健康检查、网页文件）：成功的不写访问日志，失败的照写。
func Quiet(c *gin.Context) { c.Set(ctxQuiet, true) }

// accessLog 给每个请求记一条日志，请求结束时写。不记请求头、请求体和响应体，地址先经过 maskPath 和 maskQuery。
func accessLog(c *gin.Context) {
	start := time.Now()
	c.Next()
	status := c.Writer.Status()
	gone, isGone := c.Get(ctxGone)
	if isGone {
		status = StatusClientGone
	}
	if c.GetBool(ctxQuiet) && status < http.StatusBadRequest {
		return
	}
	level := slog.LevelInfo
	if status >= http.StatusInternalServerError {
		level = slog.LevelWarn // 出错的原因由各模块另记一条 ERROR
	}
	attrs := []slog.Attr{slog.String("method", cutLog(c.Request.Method)), slog.String("path", maskPath(c.Request.URL.Path)), slog.Int("status", status),
		slog.Int64("ms", time.Since(start).Milliseconds()), slog.Int("bytes", max(c.Writer.Size(), 0)), slog.String("ip", c.ClientIP())}
	if q := maskQuery(c.Request.URL.RawQuery); q != "" {
		attrs = append(attrs, slog.String("query", q))
	}
	if id := c.GetInt64(ctxUser); id != 0 {
		attrs = append(attrs, slog.Int64("user_id", id))
	}
	if isGone {
		attrs = append(attrs, slog.Any("err", gone))
	}
	slog.LogAttrs(c.Request.Context(), level, "请求", attrs...)
}

const (
	masked    = "***"
	maxLogged = 300
)

// maskPath 把群机器人地址里的密钥和后面接着的签名换成 ***，别的路径里超过 40 个字符的一段也换掉：编号最长的是 36 个字符的 UUID。
func maskPath(p string) string {
	if len(p) > len(HookPrefix) && strings.HasPrefix(p, HookPrefix) {
		return HookPrefix + masked
	}
	parts := strings.Split(p, "/")
	for i, s := range parts {
		if len(s) > 40 {
			parts[i] = masked
		}
	}
	return cutLog(strings.Join(parts, "/"))
}

// maskQuery 只留下参数名，值都换成 ***：里面有下载票据、登录码、签名和搜索关键词。
func maskQuery(raw string) string {
	if raw == "" {
		return ""
	}
	q, _ := url.ParseQuery(raw) // 写错的那几个参数不要，其余照记
	names := make([]string, 0, len(q))
	for name := range q {
		names = append(names, maskPath(name)+"="+masked)
	}
	slices.Sort(names)
	return cutLog(strings.Join(names, "&"))
}

func cutLog(s string) string {
	if len(s) > maxLogged {
		return strings.ToValidUTF8(s[:maxLogged], "") + "…"
	}
	return s
}

// recovered 处理崩溃的请求：记下位置，回 500。不用 gin.Recovery：连接断开时它把请求头和查询串写进日志，格式也不是 JSON。
func recovered(c *gin.Context, reason any) {
	slog.ErrorContext(c.Request.Context(), "处理请求时崩溃", "method", cutLog(c.Request.Method), "path", maskPath(c.Request.URL.Path), "panic", fmt.Sprint(reason), "stack", string(debug.Stack()))
	if c.Writer.Written() {
		c.Abort()
		return
	}
	writeOuter(c, http.StatusInternalServerError, protocol.CodeInternal, "服务器出错了，请稍后再试")
}
