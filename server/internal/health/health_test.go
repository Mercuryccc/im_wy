package health

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gin-gonic/gin"
)

type fakeProbe struct {
	err   atomic.Pointer[error]
	calls atomic.Int32
	block chan struct{}
}

func (f *fakeProbe) probe(ctx context.Context) error {
	f.calls.Add(1)
	if f.block != nil {
		<-f.block
	}
	if e := f.err.Load(); e != nil {
		return *e
	}
	return nil
}

func (f *fakeProbe) fail(err error) { f.err.Store(&err) }
func (f *fakeProbe) ok()            { f.err.Store(nil) }

func readyz(t *testing.T, c *Checker) (int, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	c.Register(r)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	return w.Code, w.Body.String()
}

// 调用方快到期的 ctx 不影响结果：不会在缓存里留下“超时”。
func TestCheckIgnoresCaller(t *testing.T) {
	c := New(Check{Name: "mysql", Required: true, Probe: func(ctx context.Context) error { return ctx.Err() }})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if r := c.Check(ctx); !r.Ready {
		t.Errorf("= %+v", r)
	}
}

func TestReadyz(t *testing.T) {
	mysql, redis, mq, es := &fakeProbe{}, &fakeProbe{}, &fakeProbe{}, &fakeProbe{}
	now := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	c := New(
		Check{Name: "mysql", Required: true, Probe: mysql.probe},
		Check{Name: "redis", Required: true, Probe: redis.probe},
		Check{Name: "rabbitmq", Required: true, Probe: mq.probe},
		Check{Name: "elasticsearch", Probe: es.probe},
	)
	c.now = func() time.Time { return now }

	// 不必需的一项坏了：照样就绪。
	es.fail(errors.New("red"))
	if code, body := readyz(t, c); code != http.StatusOK || body != `{"status":"ready"}` {
		t.Errorf("就绪 = %d %s", code, body)
	}
	// 5 秒内用缓存，不再检查。
	redis.fail(errors.New("connection refused"))
	now = now.Add(4 * time.Second)
	if code, _ := readyz(t, c); code != http.StatusOK || redis.calls.Load() != 1 {
		t.Errorf("缓存期内 = %d，检查了 %d 次", code, redis.calls.Load())
	}
	// 过了 5 秒重新检查：Redis 不可用，503，不带细节。
	now = now.Add(2 * time.Second)
	if code, body := readyz(t, c); code != http.StatusServiceUnavailable || body != `{"status":"not_ready"}` {
		t.Errorf("Redis 不可用 = %d %s", code, body)
	}
	rep := c.Check(context.Background())
	if rep.Ready || rep.Results[1].Name != "redis" || rep.Results[1].Err == nil || rep.Results[0].Err != nil {
		t.Errorf("Report = %+v", rep)
	}
	// 恢复后下一次检查就绪。
	redis.ok()
	now = now.Add(6 * time.Second)
	if code, _ := readyz(t, c); code != http.StatusOK {
		t.Errorf("恢复后 = %d", code)
	}
}

func TestProbeTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) { // 假时钟：等了多久一点不差
		slow := &fakeProbe{block: make(chan struct{})}
		defer close(slow.block)
		c := New(Check{Name: "rabbitmq", Required: true, Probe: slow.probe})
		start := time.Now()
		rep := c.Check(t.Context())
		if rep.Ready || !errors.Is(rep.Results[0].Err, ErrTimeout) {
			t.Errorf("卡住的检查 = %+v", rep)
		}
		if d := time.Since(start); d != probeTimeout {
			t.Errorf("等了 %s", d)
		}
	})
}
