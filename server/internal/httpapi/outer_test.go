package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// 给接入系统和脚本调的接口，路径或方法写错、处理函数崩溃时，错误也是它们各自的格式。
func TestOuterErrors(t *testing.T) {
	r := NewRouter(func(r *gin.Engine) {
		boom := func(c *gin.Context) {
			c.Header("X-Request-Id", "req_1")
			panic("x")
		}
		for _, p := range []string{"/open/v1/messages", "/hooks/robot/*key", "/oauth2/token", "/cas/serviceValidate"} {
			r.POST(p, boom)
		}
	})
	const cas = `<cas:authenticationFailure code="INTERNAL_ERROR">服务器出错了，请稍后再试</cas:authenticationFailure>`
	for _, x := range []struct {
		method, path string
		status       int
		want         string
	}{
		{"POST", "/open/v1/message", 404, `{"code":"not_found","msg":"接口不存在","request_id":"req_`},
		{"GET", "/open/v1/messages", 404, `{"code":"not_found",`},
		{"POST", "/open/v1/messages", 500, `{"code":"internal","msg":"服务器出错了，请稍后再试","request_id":"req_1"}`},
		{"POST", "/hooks/robot", 404, `{"errcode":404,"errmsg":"接口不存在","code":"not_found"}`},
		{"POST", "/hooks/robot/k", 500, `{"errcode":500,"errmsg":"服务器出错了，请稍后再试","code":"internal"}`},
		{"GET", "/oauth2/token", 404, `{"error":"invalid_request","error_description":"接口不存在"}`},
		{"GET", "/.well-known/x", 404, `{"error":"invalid_request",`},
		{"POST", "/oauth2/token", 500, `{"error":"server_error","error_description":"服务器出错了，请稍后再试"}`},
		{"POST", "/cas/serviceValidate", 200, cas},
		{"GET", "/cas/serviceValidate", 404, `{"err":{"code":"not_found"`},
		{"GET", "/open/v10", 404, `{"err":{"code":"not_found"`},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(x.method, x.path, nil))
		body := w.Body.String()
		if w.Code != x.status || !strings.Contains(body, x.want) {
			t.Errorf("%s %s = %d %s，应为 %d %s", x.method, x.path, w.Code, body, x.status, x.want)
		}
		if id := w.Header().Get("X-Request-Id"); strings.HasPrefix(x.path, "/open/v1/") && (id == "" || !strings.Contains(body, `"request_id":"`+id+`"`)) {
			t.Errorf("%s %s 的请求编号 = %q，响应体 %s", x.method, x.path, id, body)
		}
		if strings.HasPrefix(x.path, "/oauth2/") && w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s 可以缓存", x.method, x.path)
		}
	}
}

func TestHookKey(t *testing.T) {
	for path, want := range map[string]string{
		"/hooks/robot/k":                           "k ",
		"/hooks/robot/k?timestamp=1&sign=a":        "k timestamp=1&sign=a",
		"/hooks/robot/k&timestamp=1&sign=a%2Fb%3D": "k timestamp=1&sign=a%2Fb%3D",
		"/hooks/robot/k&timestamp=1&sign=a/b=?x=1": "k timestamp=1&sign=a/b=&x=1",
		"/hooks/robot/%6b%26x&timestamp=1":         "k&x timestamp=1",
		"/hooks/robot/":                            " ",
	} {
		r := httptest.NewRequest(http.MethodPost, path, nil)
		if got := HookKey(r) + " " + r.URL.RawQuery; got != want {
			t.Errorf("%s = %q，应为 %q", path, got, want)
		}
	}
}
