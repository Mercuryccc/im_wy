package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// 只放行桌面端的页面：别的来源、写法相近的来源都拿不到跨源响应头，浏览器会拦下。
func TestCrossOrigin(t *testing.T) {
	r := NewRouter(func(r *gin.Engine) {
		ok := func(c *gin.Context) { c.Status(http.StatusOK) }
		r.POST("/api/v1/x", ok)
		r.GET("/readyz", ok)
		r.GET("/login", ok)
	})
	do := func(method, path, origin string, header ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		for i := 0; i+1 < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	preflight := []string{"Access-Control-Request-Method", "PUT", "Access-Control-Request-Headers", "authorization,x-chunk-sha256"}

	w := do(http.MethodOptions, "/api/v1/uploads/1/chunks/0", desktopOrigin, preflight...)
	h := w.Header()
	if w.Code != http.StatusNoContent || h.Get("Access-Control-Allow-Origin") != "http://tauri.localhost" ||
		!strings.Contains(h.Get("Access-Control-Allow-Methods"), "PUT") || !strings.Contains(h.Get("Access-Control-Allow-Headers"), "X-Chunk-SHA256") {
		t.Errorf("预检 = %d %v", w.Code, h)
	}
	for path, code := range map[string]int{"/api/v1/x": http.StatusOK, "/api/v1/nope": http.StatusNotFound} { // 出错的响应也要读得到
		w := do(http.MethodPost, path, desktopOrigin)
		h := w.Header()
		if w.Code != code || h.Get("Access-Control-Allow-Origin") != desktopOrigin || h.Get("Access-Control-Expose-Headers") != "Content-Range, Retry-After" ||
			h.Get("Vary") != "Origin" || h.Get("Access-Control-Allow-Credentials") != "" {
			t.Errorf("%s = %d %v", path, w.Code, h)
		}
	}
	if w := do(http.MethodGet, "/readyz", desktopOrigin); w.Header().Get("Access-Control-Allow-Origin") != desktopOrigin {
		t.Errorf("/readyz = %v", w.Header())
	}

	for _, origin := range []string{"", "null", "https://tauri.localhost", "http://tauri.localhost:8080", "http://tauri.localhost.example.com",
		"http://localhost", "http://im.local"} {
		for _, w := range []*httptest.ResponseRecorder{do(http.MethodPost, "/api/v1/x", origin), do(http.MethodOptions, "/api/v1/x", origin, preflight...)} {
			for name := range w.Header() {
				if strings.HasPrefix(name, "Access-Control-") {
					t.Errorf("来源 %q 拿到了 %s", origin, name)
				}
			}
			if w.Header().Get("Vary") != "Origin" {
				t.Errorf("来源 %q：Vary = %q", origin, w.Header().Get("Vary"))
			}
		}
	}
	if w := do(http.MethodGet, "/login", desktopOrigin); w.Header().Get("Access-Control-Allow-Origin") != "" || w.Header().Get("Vary") != "" {
		t.Errorf("网页不用跨源：%v", w.Header())
	}
}
