package ratelimit_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/httpapi"
	"im/server/internal/kv"
	"im/server/internal/kv/kvtest"
	"im/server/internal/ratelimit"
)

func do(t *testing.T, h http.Handler, path, ip string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.RemoteAddr = ip + ":40000"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func router(l *ratelimit.Limiter, release <-chan struct{}) http.Handler {
	ok := func(c *gin.Context) { c.String(http.StatusOK, "ok") }
	rule := ratelimit.PerMinute("t.ip", 2)
	return httpapi.NewRouter(func(r *gin.Engine) {
		r.GET("/a", l.ByIP(rule), ok)
		r.GET("/b", l.ByIP(rule), ok) // 同名规则共用计数
		r.GET("/user", l.By(ratelimit.PerHour("t.user", 1), func(c *gin.Context) string { return c.Query("u") }), ok)
		r.GET("/dl", l.ConcurrentByIP("t.dl", 1, time.Minute), func(c *gin.Context) {
			if release != nil {
				<-release
			}
			ok(c)
		})
	})
}

func TestLimiter(t *testing.T) {
	kvc, _ := kvtest.New(t)
	h := router(ratelimit.New(kvc, nil), nil)
	if w := do(t, h, "/a", "10.0.0.1"); w.Code != http.StatusOK {
		t.Fatalf("第 1 次 = %d", w.Code)
	}
	if w := do(t, h, "/b", "10.0.0.1"); w.Code != http.StatusOK {
		t.Fatalf("第 2 次 = %d", w.Code)
	}
	w := do(t, h, "/a", "10.0.0.1")
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "30" || !strings.Contains(w.Body.String(), `"rate_limited"`) {
		t.Errorf("第 3 次 = %d Retry-After %q %s", w.Code, w.Header().Get("Retry-After"), w.Body.String())
	}
	if w := do(t, h, "/a", "10.0.0.2"); w.Code != http.StatusOK {
		t.Errorf("别的 IP = %d", w.Code)
	}
	if w := do(t, h, "/user?u=12", "10.0.0.1"); w.Code != http.StatusOK {
		t.Errorf("用户第 1 次 = %d", w.Code)
	}
	if w := do(t, h, "/user?u=12", "10.0.0.3"); w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "3600" {
		t.Errorf("同一用户换 IP = %d %q", w.Code, w.Header().Get("Retry-After"))
	}
}

func TestConcurrentByIP(t *testing.T) {
	kvc, _ := kvtest.New(t)
	release := make(chan struct{})
	h := router(ratelimit.New(kvc, nil), release)
	var wg sync.WaitGroup
	first := make(chan int, 1)
	wg.Go(func() { first <- do(t, h, "/dl", "10.0.0.1").Code })
	// 等第一个占上名额。
	deadline := time.Now().Add(5 * time.Second)
	for {
		w := do(t, h, "/dl", "10.0.0.1")
		if w.Code == http.StatusTooManyRequests {
			if w.Header().Get("Retry-After") != "10" {
				t.Errorf("Retry-After = %q", w.Header().Get("Retry-After"))
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("第二个下载没被挡住")
		}
		time.Sleep(20 * time.Millisecond)
	}
	close(release)
	wg.Wait()
	if code := <-first; code != http.StatusOK {
		t.Errorf("第一个下载 = %d", code)
	}
	if w := do(t, h, "/dl", "10.0.0.1"); w.Code != http.StatusOK {
		t.Errorf("释放后 = %d", w.Code)
	}
}

// 不接限流（nil）或 Redis 不可用时都放行。
func TestFailOpen(t *testing.T) {
	down := kv.Open("127.0.0.1:1", "")
	defer func() { _ = down.Close() }()
	for name, l := range map[string]*ratelimit.Limiter{"nil": nil, "redis_down": ratelimit.New(down, nil)} {
		h := router(l, nil)
		for i := range 3 {
			for _, path := range []string{"/a", "/user?u=1", "/dl"} {
				w := do(t, h, path, "10.0.0.1")
				body, _ := io.ReadAll(w.Body)
				if w.Code != http.StatusOK {
					t.Errorf("%s 第 %d 次 %s = %d %s", name, i+1, path, w.Code, body)
				}
			}
		}
	}
}
