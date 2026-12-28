package httpapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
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

// 对方一直不读的 JSON 响应到时间写出错、断开；别的响应不受影响，同一个连接后面的请求也不受影响。
func TestJSONDeadline(t *testing.T) {
	const limit = 300 * time.Millisecond
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(jsonWithin(limit))
	left := make(chan error, 1)
	big := strings.Repeat("x", 32<<20) // 比本机 TCP 缓冲大得多
	r.GET("/json", func(c *gin.Context) {
		c.JSON(http.StatusOK, big)
		var err error
		for i := 0; i < 64 && err == nil; i++ { // Windows 会把一次写的内容整个收下，再写才等
			_, err = c.Writer.WriteString(big[:1<<20])
		}
		left <- err
	})
	r.GET("/file", func(c *gin.Context) {
		c.Header("Content-Type", "application/octet-stream")
		_, err := io.WriteString(c.Writer, big)
		left <- err
	})
	r.GET("/small", func(c *gin.Context) { c.JSON(http.StatusOK, "x") })
	srv := httptest.NewUnstartedServer(nil)
	srv.Config = NewServer(r)
	srv.Start()
	t.Cleanup(srv.Close) // 在下面的连接都关掉以后
	dial := func(path string) net.Conn {
		conn, err := net.Dial("tcp", srv.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		_, _ = fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: x\r\n\r\n", path)
		return conn
	}
	stuck := dial("/json")
	select {
	case err := <-left:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("到时间以后 = %v", err)
		}
		_ = stuck.SetReadDeadline(time.Now().Add(10 * time.Second))
		if _, err := io.Copy(io.Discard, stuck); errors.Is(err, os.ErrDeadlineExceeded) {
			t.Error("到时间以后没有断开")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("对方不读，JSON 响应一直写不完")
	}
	conn := dial("/file")
	select {
	case err := <-left:
		t.Fatalf("下载也有了写期限：%v", err)
	case <-time.After(3 * limit):
	}
	go func() { _, _ = io.Copy(io.Discard, conn) }()
	select {
	case err := <-left:
		if err != nil {
			t.Errorf("接着读的下载 = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Error("下载没有完成")
	}

	c := &http.Client{Transport: &http.Transport{MaxConnsPerHost: 1}}
	defer c.CloseIdleConnections()
	for _, path := range []string{"/small", "/file"} { // 先发过 JSON 的连接，再慢慢下载
		resp, err := c.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		if path == "/file" {
			time.Sleep(2 * limit)
		}
		n, err := io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if err != nil || path == "/file" && n != int64(len(big)) {
			t.Errorf("%s = %d 字节 %v", path, n, err)
		}
	}
}
