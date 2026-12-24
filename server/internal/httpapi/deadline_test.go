package httpapi

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// 请求体只发一半的到时间断开，包括没有这个地址的和 80 端口的；处理得久的不受影响。
func TestBodyDeadline(t *testing.T) {
	const limit = 200 * time.Millisecond
	r := newRouter(limit, func(r *gin.Engine) {
		slow := func(c *gin.Context) {
			_, err := io.Copy(io.Discard, c.Request.Body)
			time.Sleep(2 * limit)
			c.String(http.StatusOK, "%v %v", err, context.Cause(c.Request.Context()))
		}
		r.GET("/slow", slow)
		r.POST("/slow", slow)
		r.POST("/upload", BodyWithin(time.Minute), slow)
	})
	for name, h := range map[string]http.Handler{"443": r, "80": secure(limit, http.NotFoundHandler())} {
		srv := httptest.NewUnstartedServer(nil)
		srv.Config = NewServer(h)
		srv.Start()
		t.Cleanup(srv.Close)
		half := func(line string, wait time.Duration) error {
			conn, err := net.Dial("tcp", srv.Listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			_, _ = fmt.Fprintf(conn, "%s HTTP/1.1\r\nHost: x\r\nContent-Length: 100\r\n\r\n1", line)
			_ = conn.SetReadDeadline(time.Now().Add(wait))
			_, err = io.Copy(io.Discard, conn)               // 对方断开时返回 nil 或“连接被重置”，等不到时超时
			if e, ok := err.(net.Error); ok && e.Timeout() { //nolint:errorlint // 直接来自 net
				return err
			}
			return nil
		}
		for _, line := range []string{"POST /nope", "OPTIONS *"} {
			if err := half(line, 5*time.Second); err != nil {
				t.Errorf("%s 端口 %s 请求体只发一半：没有断开", name, line)
			}
		}
		// 没有请求体的 OPTIONS * 也经过我们的中间件
		req, _ := http.NewRequest(http.MethodOptions, srv.URL, nil)
		req.URL.Path = "*"
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s 端口 OPTIONS * = %d %v", name, resp.StatusCode, resp.Header)
		}
		if name == "443" && half("POST /upload", 4*limit) == nil {
			t.Error("放宽了时限的接口断开得太早")
		}
	}
	srv := httptest.NewServer(r)
	defer srv.Close()
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		var body io.Reader
		if method == http.MethodPost {
			body = strings.NewReader("{}")
		}
		req, _ := http.NewRequest(method, srv.URL+"/slow", body)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if string(got) != "<nil> <nil>" {
			t.Errorf("%s 处理得比时限久 = %q", method, got)
		}
	}
}
