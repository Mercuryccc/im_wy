package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"im/server/internal/httpapi"
)

func site(t *testing.T, files ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("内容："+name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestSite(t *testing.T) {
	dir := site(t, "client/index.html", "client/popup.html", "client/assets/main-1a2b.js", "client/pdfjs/5.4/cmaps/GBK.bcmap",
		"admin/index.html", "admin/assets/admin-3c4d.css", "secret.txt")
	s, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	r := httpapi.NewRouter(func(r *gin.Engine) { r.GET("/api/v1/x", func(c *gin.Context) { c.Status(http.StatusOK) }) }, s.Register)
	do := func(method, path string, header ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		for i := 0; i+1 < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	const html, forever = "text/html; charset=utf-8", "public, max-age=31536000, immutable"
	for _, c := range []struct{ path, file, contentType, cache string }{
		{"/", "client/index.html", html, "no-cache"},
		{"/login?sso_req=abc", "client/index.html", html, "no-cache"},
		{"/download", "client/index.html", html, "no-cache"},
		{"/notices/88", "client/index.html", html, "no-cache"},
		{"/spaces/3/entries/901", "client/index.html", html, "no-cache"},
		{"/popup.html", "client/popup.html", html, "no-cache"},
		{"/assets/main-1a2b.js", "client/assets/main-1a2b.js", "text/javascript; charset=utf-8", forever},
		{"/pdfjs/5.4/cmaps/GBK.bcmap", "client/pdfjs/5.4/cmaps/GBK.bcmap", "application/octet-stream", forever},
		{"/admin/", "admin/index.html", html, "no-cache"},
		{"/admin/org/users", "admin/index.html", html, "no-cache"},
		{"/admin/assets/admin-3c4d.css", "admin/assets/admin-3c4d.css", "text/css; charset=utf-8", forever},
	} {
		w := do(http.MethodGet, c.path)
		h := w.Header()
		if w.Code != http.StatusOK || w.Body.String() != "内容："+c.file || h.Get("Content-Type") != c.contentType ||
			h.Get("Cache-Control") != c.cache || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Content-Security-Policy") != httpapi.PolicyPage {
			t.Errorf("%s = %d %q %v", c.path, w.Code, w.Body, h)
		}
		if w := do(http.MethodGet, c.path, "If-None-Match", h.Get("ETag")); w.Code != http.StatusNotModified {
			t.Errorf("%s 没变时应返回 304，实际 %d", c.path, w.Code)
		}
		if w := do(http.MethodHead, c.path); w.Code != http.StatusOK || w.Body.Len() != 0 {
			t.Errorf("HEAD %s = %d %q", c.path, w.Code, w.Body)
		}
	}

	// 没有的脚本、接口和目录外的文件都是 JSON 404，不回退到网页
	for _, p := range []string{"/assets/main-old.js", "/assets/", "/admin/assets/old.js", "/admin/index.htm", "/nope", "/secret.txt", "/assets/../../secret.txt",
		"/admin/..%2f..%2fsecret.txt", "/api/v1/nope", "/api/v1/notices/88", "/open/v1/nope", "/oauth2/authorize", "/cas/login"} {
		if w := do(http.MethodGet, p); w.Code != http.StatusNotFound || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") || w.Header().Get("Cache-Control") == forever || w.Header().Get("Content-Security-Policy") == httpapi.PolicyPage {
			t.Errorf("%s = %d %q %v", p, w.Code, w.Body, w.Header())
		}
	}
	if w := do(http.MethodPost, "/login"); w.Code != http.StatusNotFound {
		t.Errorf("POST /login = %d", w.Code)
	}
	if w := do(http.MethodGet, "/admin"); w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != "/admin/" || w.Header().Get("X-Frame-Options") != "DENY" {
		t.Errorf("/admin = %d %v", w.Code, w.Header())
	}
	if w := do(http.MethodGet, "/api/v1/x"); w.Code != http.StatusOK {
		t.Errorf("接口 = %d", w.Code)
	}
}

// 目录填错、少放了一份产物时启动就报错，不要等到有人打开页面才发现。
func TestLoadIncomplete(t *testing.T) {
	for want, dir := range map[string]string{
		"没有 admin/index.html":  site(t, "client/index.html", "admin/assets/a.js"),
		"没有 client/index.html": site(t, "admin/index.html"),
	} {
		if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s：%v", want, err)
		}
	}
	if _, err := Load(filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Error("目录不存在时应报错")
	}
}
