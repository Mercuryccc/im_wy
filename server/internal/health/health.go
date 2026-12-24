// Package health 是就绪检查（docs/api/http/monitor.md「GET /readyz」）：MySQL、Redis、RabbitMQ 都可用时就绪，
// 不检查 Elasticsearch（搜索不可用时聊天照常，不应触发主备切换）。
package health

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/httpapi"
	"im/server/internal/protocol"
)

// 每项检查的超时和结果的缓存时间（docs/api/http/monitor.md）。
const (
	probeTimeout = 2 * time.Second
	cacheFor     = 5 * time.Second
)

// 各项检查的名字（protocol.MonitorComponent.Name）。
const (
	MySQL    = "mysql"
	Redis    = "redis"
	RabbitMQ = "rabbitmq"
)

// Check 是一项检查。Required 为 true 的计入就绪。
type Check struct {
	Name     string
	Required bool
	Probe    func(ctx context.Context) error
}

// Result 是一项检查的结果。
type Result struct {
	Name     string
	Required bool
	Err      error // nil 表示可用
	Latency  time.Duration
}

// Report 是一次检查的全部结果。
type Report struct {
	Ready     bool
	Results   []Result
	CheckedAt time.Time
}

// Checker 做就绪检查，结果缓存一小段时间，免得健康检查打满依赖。可并发使用。
type Checker struct {
	checks  []Check
	timeout time.Duration
	ttl     time.Duration
	now     func() time.Time

	mu   sync.Mutex
	last *Report
}

// New 返回 Checker。
func New(checks ...Check) *Checker {
	return &Checker{checks: checks, timeout: probeTimeout, ttl: cacheFor, now: time.Now}
}

// ErrTimeout 是一项检查没有在限时内完成。
var ErrTimeout = errors.New("检查超时")

// Check 返回检查结果：缓存还没过期就直接返回，否则并发地检查每一项，每项最多等 2 秒。只受这 2 秒约束，不管调用方的 ctx
// 什么时候结束：调用方断开或快到期了，不应让缓存里留下“超时”的结果。
func (c *Checker) Check(ctx context.Context) Report {
	c.mu.Lock()
	defer c.mu.Unlock()
	ctx = context.WithoutCancel(ctx)
	if c.last != nil && c.now().Sub(c.last.CheckedAt) < c.ttl {
		return *c.last
	}
	results := make([]Result, len(c.checks))
	var wg sync.WaitGroup
	for i, ck := range c.checks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = c.probe(ctx, ck)
		}()
	}
	wg.Wait()
	r := Report{Ready: true, Results: results, CheckedAt: c.now()}
	for _, res := range results {
		if res.Required && res.Err != nil {
			r.Ready = false
		}
	}
	c.last = &r
	return r
}

// probe 做一项检查；探测函数不理会 ctx 时也最多等 timeout（它在后台自己结束）。
func (c *Checker) probe(ctx context.Context, ck Check) Result {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	start := time.Now()
	done := make(chan error, 1)
	go func() { done <- ck.Probe(ctx) }()
	var err error
	select {
	case err = <-done:
	case <-ctx.Done():
		err = ErrTimeout
	}
	return Result{Name: ck.Name, Required: ck.Required, Err: err, Latency: time.Since(start)}
}

// Register 挂上 GET /readyz，传给 httpapi.NewRouter。响应不带任何内部细节。
func (c *Checker) Register(r *gin.Engine) {
	r.GET("/readyz", func(ctx *gin.Context) {
		httpapi.Quiet(ctx)
		if c.Check(ctx.Request.Context()).Ready {
			ctx.JSON(http.StatusOK, protocol.MonitorReadyResponse{Status: protocol.MonitorReady})
			return
		}
		ctx.JSON(http.StatusServiceUnavailable, protocol.MonitorReadyResponse{Status: protocol.MonitorNotReady})
	})
}
