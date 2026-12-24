// Package ratelimit 是 HTTP 接口的频率限制（各接口文档的「频率限制」）：超过时返回 429 rate_limited，带 Retry-After。
// 计数放 Redis（kv.Limiter 令牌桶、kv.Client.Acquire 同时进行的请求数）。
//
// Redis 不可用时放行并记服务日志：限频是防滥用的，不应让 Redis 故障挡住登录和通讯录（Redis 不可用时就绪检查已经失败）。
// nil 的 *Limiter 什么都不限，测试和接口桩不用接 Redis。
package ratelimit

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/httpapi"
	"im/server/internal/kv"
	"im/server/internal/protocol"
)

// Rule 是一条限额。Name 相同的规则共用一个计数（文档里同一行列了几个接口时）。
type Rule struct {
	Name  string
	Limit kv.Limit
}

// PerMinute 是每分钟 n 次。
func PerMinute(name string, n int) Rule {
	return Rule{Name: name, Limit: kv.Limit{Count: n, Per: time.Minute}}
}

// PerHour 是每小时 n 次。
func PerHour(name string, n int) Rule {
	return Rule{Name: name, Limit: kv.Limit{Count: n, Per: time.Hour}}
}

// Buckets 是按次数的计数（kv.Limiter），Slots 是同时进行的请求数（kv.Client）。
type (
	Buckets interface {
		Allow(ctx context.Context, name, subject string, lim kv.Limit, now time.Time) (bool, time.Duration, error)
	}
	Slots interface {
		Acquire(ctx context.Context, name, subject string, limit int, hold time.Duration, now time.Time) (string, bool, error)
		Release(ctx context.Context, name, subject, token string) error
	}
)

// Limiter 检查频率限制。
type Limiter struct {
	l   Buckets
	kv  Slots
	log *slog.Logger
	now func() time.Time
}

// New 返回频率限制。
func New(b Buckets, s Slots, log *slog.Logger) *Limiter {
	if log == nil {
		log = slog.Default()
	}
	return &Limiter{l: b, kv: s, log: log, now: time.Now}
}

// Check 从 subject 的桶里取一个令牌；超过时写 429 响应并中止请求，返回 false。
func (l *Limiter) Check(c *gin.Context, r Rule, subject string) bool {
	if l == nil {
		return true
	}
	ok, wait, err := l.l.Allow(c.Request.Context(), r.Name, subject, r.Limit, l.now())
	if err != nil {
		l.log.WarnContext(c.Request.Context(), "频率限制不可用，放行", "rule", r.Name, "err", err)
		return true
	}
	if !ok {
		Reject(c, wait)
		return false
	}
	return true
}

// Reject 写 429 rate_limited，Retry-After 为 wait 向上取整的秒数（至少 1 秒），并中止请求。
func Reject(c *gin.Context, wait time.Duration) {
	secs := max(1, int((wait+time.Second-1)/time.Second))
	c.Header("Retry-After", strconv.Itoa(secs))
	httpapi.WriteError(c, http.StatusTooManyRequests, protocol.Error{
		Code: protocol.CodeRateLimited, Msg: "操作太频繁，请稍后再试",
	})
	c.Abort()
}

// ByIP 是按来源 IP 计数的中间件。
func (l *Limiter) ByIP(r Rule) gin.HandlerFunc {
	return l.By(r, func(c *gin.Context) string { return c.ClientIP() })
}

// By 是按 subject(c) 计数的中间件；按用户、设备计数的放在登录校验之后。
func (l *Limiter) By(r Rule, subject func(*gin.Context) string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if l.Check(c, r, subject(c)) {
			c.Next()
		}
	}
}

// ConcurrentRetry 是同时进行的请求超过上限时让客户端等的时间。
const ConcurrentRetry = 10 * time.Second

// ConcurrentByIP 限制同一来源 IP 同时进行的请求数（例如下载）；hold 是一次请求最长占用名额的时间，超过后名额自动释放。
func (l *Limiter) ConcurrentByIP(name string, limit int, hold time.Duration) gin.HandlerFunc {
	return l.ConcurrentBy(name, limit, hold, func(c *gin.Context) string { return c.ClientIP() })
}

// ConcurrentBy 限制同一 subject(c) 同时进行的请求数（例如每人同时上传的分块）；按用户计数的放在登录校验之后。
func (l *Limiter) ConcurrentBy(name string, limit int, hold time.Duration, subject func(*gin.Context) string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if l == nil {
			c.Next()
			return
		}
		sub := subject(c)
		token, ok, err := l.kv.Acquire(c.Request.Context(), name, sub, limit, hold, l.now())
		if err != nil {
			l.log.WarnContext(c.Request.Context(), "并发限制不可用，放行", "rule", name, "err", err)
			c.Next()
			return
		}
		if !ok {
			Reject(c, ConcurrentRetry)
			return
		}
		defer func() {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 2*time.Second)
			defer cancel()
			if err := l.kv.Release(ctx, name, sub, token); err != nil {
				l.log.WarnContext(ctx, "释放并发名额失败，到期后自动释放", "rule", name, "err", err)
			}
		}()
		c.Next()
	}
}
