package httpapi

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// 访问日志：每个请求一条 JSON，写明是谁、结果和用时；令牌、票据、密钥、搜索关键词和请求体都不出现；成功的健康检查不记。
func TestAccessLog(t *testing.T) {
	var out bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	fail := false
	r := NewRouter(func(r *gin.Engine) {
		r.POST("/api/v1/files/:id", func(c *gin.Context) {
			SetUser(c, 21)
			c.String(http.StatusOK, "正文")
		})
		r.GET("/api/v1/panic", func(*gin.Context) { panic("数组越界") })
		r.GET("/api/v1/late", func(c *gin.Context) {
			c.String(http.StatusOK, "写了一半")
			panic("数组越界")
		})
		r.GET("/assets/x.js", func(c *gin.Context) {
			Quiet(c)
			if fail {
				c.Status(http.StatusNotFound)
			}
		})
	})
	do := func(method, target string) (*httptest.ResponseRecorder, map[string]any) {
		t.Helper()
		out.Reset()
		req := httptest.NewRequest(method, target, strings.NewReader(`{"text":"secret-body"}`))
		req.RemoteAddr = "192.0.2.7:5000"
		req.Header.Set("Authorization", "Bearer secret-token")
		req.Header.Set("Cookie", "im_refresh=secret-cookie")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if s := out.String(); strings.Contains(s, "secret") || strings.Contains(s, "正文") {
			t.Errorf("%s 的日志里有不该有的内容：%s", target, s)
		}
		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		v := map[string]any{}
		if last := lines[len(lines)-1]; last != "" {
			if err := json.Unmarshal([]byte(last), &v); err != nil {
				t.Fatalf("不是 JSON：%s", last)
			}
		}
		return w, v
	}

	_, v := do(http.MethodPost, "/api/v1/files/55?ticket=secret-ticket&q=secret&q=secret2&%zz=secret")
	for k, want := range map[string]any{"method": "POST", "path": "/api/v1/files/55", "query": "q=***&ticket=***", "status": 200.0, "bytes": 6.0, "ip": "192.0.2.7", "user_id": 21.0} {
		if v[k] != want {
			t.Errorf("%s = %v，应为 %v", k, v[k], want)
		}
	}
	if _, v := do(http.MethodPost, "/hooks/robot/secret"+strings.Repeat("k", 37)+"?sign=secret"); v["path"] != "/hooks/robot/***" || v["status"] != 404.0 {
		t.Errorf("机器人地址 = %v", v)
	}
	if _, v := do(http.MethodPost, "/hooks/robot/k&timestamp=1&sign=se/cret"); v["path"] != "/hooks/robot/***" {
		t.Errorf("接在地址后面的签名 = %v", v)
	}
	if _, v := do(http.MethodGet, "/"+strings.Repeat("很长/", 200)); len(v["path"].(string)) > maxLogged+3 {
		t.Errorf("很长的地址 = %v", v["path"])
	}
	if _, v := do(strings.Repeat("A", 1000), "/nope"); len(v["method"].(string)) > maxLogged+3 {
		t.Errorf("很长的方法 = %v", v["method"])
	}
	if w, v := do(http.MethodPost, "/api/v1/files/55/"); w.Code != http.StatusNotFound || v["status"] != 404.0 {
		t.Errorf("末尾多一个斜杠 = %d %v", w.Code, v)
	}

	w, v := do(http.MethodGet, "/api/v1/panic?ticket=secret")
	if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), `"internal"`) || v["status"] != 500.0 || v["level"] != "WARN" {
		t.Errorf("崩溃 = %d %s %v", w.Code, w.Body, v)
	}
	if s := out.String(); !strings.Contains(s, "数组越界") || !strings.Contains(s, "accesslog_test.go") {
		t.Errorf("崩溃的日志应写明原因和位置：%s", s)
	}
	if w, _ := do(http.MethodGet, "/api/v1/late"); w.Body.String() != "写了一半" {
		t.Errorf("已经开始写响应的不再写错误体：%s", w.Body)
	}

	for _, p := range []string{"/healthz", "/assets/x.js"} {
		if do(http.MethodGet, p); out.Len() != 0 {
			t.Errorf("%s 成功时不应记日志：%s", p, out.String())
		}
	}
	fail = true
	if _, v := do(http.MethodGet, "/assets/x.js"); v["status"] != 404.0 {
		t.Errorf("网页文件找不到时要记 = %v", v)
	}
}
