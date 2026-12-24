package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// 每个响应都带安全响应头，出错的也带；任何页面都不能内联脚本，也不能被别的网页嵌入。
func TestSecurityHeaders(t *testing.T) {
	r := NewRouter(func(r *gin.Engine) {
		r.GET("/ca", func(*gin.Context) {})
		r.GET("/api/v1/panic", func(*gin.Context) { panic("数组越界") })
	})
	for h, handler := range map[string]http.Handler{"443": r, "80": Secure(http.NotFoundHandler())} {
		for path, want := range map[string]string{"/healthz": policyNone, "/api/v1/nope": policyNone, "/api/v1/panic": policyNone, "/ca": policyRoot, "/ca/": policyNone, "/nope": policyNone} {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
			for name, want := range map[string]string{"Content-Security-Policy": want, "X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY", "Referrer-Policy": "same-origin"} {
				if got := w.Header().Values(name); len(got) != 1 || got[0] != want {
					t.Errorf("%s 端口 %s 的 %s = %q", h, path, name, got)
				}
			}
		}
	}
	for _, p := range []string{policyNone, policyRoot, PolicyPage} {
		if !strings.HasPrefix(p, "default-src 'none'; ") || !strings.Contains(p, "frame-ancestors 'none'") || strings.Contains(p, "http") {
			t.Errorf("策略 = %s", p)
		}
	}
	if s := strings.Split(PolicyPage, "; "); s[1] != "script-src 'self' 'wasm-unsafe-eval'" || s[2] != "style-src 'self'" {
		t.Errorf("网页的脚本和样式 = %q", s[1:3])
	}
}
