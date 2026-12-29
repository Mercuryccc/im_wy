package httpapi

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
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

const h2Preface = "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"

func h2Frame(kind, flags byte, stream uint32, payload []byte) []byte {
	out := binary.BigEndian.AppendUint32(nil, uint32(len(payload))<<8|uint32(kind)) //nolint:gosec // 都很短
	return append(binary.BigEndian.AppendUint32(append(out, flags), stream), payload...)
}

// openH2 连上，协商用 HTTP/2。
func openH2(t *testing.T, srv *httptest.Server) *tls.Conn {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	conn, err := tls.Dial("tcp", srv.Listener.Addr().String(), &tls.Config{RootCAs: pool, ServerName: "example.com", NextProtos: []string{"h2"}, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.NetConn().Close() })
	if p := conn.ConnectionState().NegotiatedProtocol; p != "h2" {
		t.Fatalf("协商到的是 %q", p)
	}
	return conn
}

// dialH2 用 HTTP/2 连上，把流量窗口开到最大，请求 n 次 path；之后只有 read 为 true 时才读。
func dialH2(t *testing.T, srv *httptest.Server, path string, n int, read bool) {
	t.Helper()
	conn := openH2(t, srv)
	const window = 1<<31 - 1
	out := []byte(h2Preface)
	out = append(out, h2Frame(4, 0, 0, binary.BigEndian.AppendUint32([]byte{0, 4}, window))...) // SETTINGS_INITIAL_WINDOW_SIZE
	out = append(out, h2Frame(8, 0, 0, binary.BigEndian.AppendUint32(nil, window-65535))...)    // WINDOW_UPDATE
	head := append([]byte{0x82, 0x87, 0x01, 1, 'x', 0x04, byte(len(path))}, path...)            //nolint:gosec // path 很短；依次是 GET、https、主机名 x、path
	for i := range n {
		out = append(out, h2Frame(1, 5, uint32(2*i+1), head)...) //nolint:gosec // 序号很小
	}
	if _, err := conn.Write(out); err != nil {
		t.Fatal(err)
	}
	if read {
		go func() { _, _ = io.Copy(io.Discard, conn) }()
	}
}

// HTTP/2：对方不读时，到时间断开整条连接，几个响应的处理函数都返回；一直在读的下载不受影响。
func TestHTTP2Stall(t *testing.T) {
	const limit = 300 * time.Millisecond
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(jsonWithin(limit))
	left := make(chan error, 4)
	r.GET("/json", func(c *gin.Context) {
		c.Header("Content-Type", "application/json")
		_, err := c.Writer.Write(make([]byte, 16<<20))
		left <- err
	})
	r.GET("/file", func(c *gin.Context) {
		c.Header("Content-Type", "application/octet-stream")
		var err error
		for i := 0; i < 8 && err == nil; i++ {
			time.Sleep(limit / 4)
			_, err = c.Writer.Write(make([]byte, 1<<20))
		}
		left <- err
	})
	srv := httptest.NewUnstartedServer(nil)
	srv.Config = newServer(r, limit)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close) // 在下面的连接都关掉以后
	wait := func(name string, n int, broken bool) {
		t.Helper()
		for range n {
			select {
			case err := <-left:
				if (err != nil) != broken {
					t.Errorf("%s = %v", name, err)
				}
			case <-time.After(15 * time.Second): // 断开时最多再等 5 秒发 TLS 的关闭通知
				t.Fatalf("%s：处理函数一直没有返回", name)
			}
		}
	}
	dialH2(t, srv, "/file", 1, true)
	wait("一直在读的下载", 1, false)
	dialH2(t, srv, "/json", 4, false)
	wait("对方不读的 JSON", 4, true)
}

// 请求头太长：HTTP/1.1 返回 431；HTTP/2 上单独一个地址就超过的断开整条连接，没有响应。都不进处理函数。
func TestHeaderLimit(t *testing.T) {
	served := make(chan int, 4)
	srv := httptest.NewUnstartedServer(nil)
	srv.Config = NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { served <- len(r.URL.Path) }))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	plain := httptest.NewUnstartedServer(nil)
	plain.Config = NewServer(srv.Config.Handler)
	plain.Start()
	t.Cleanup(plain.Close)
	const fits, over = 80 << 10, 2 * headerMax
	check := func(name string, got, want, handled int) {
		t.Helper()
		if got != want || len(served) != handled {
			t.Errorf("%s = %d，处理了 %d 个；应为 %d，处理 %d 个", name, got, len(served), want, handled)
		}
		for len(served) > 0 {
			<-served
		}
	}

	for _, c := range []struct{ n, status, handled int }{{fits, http.StatusOK, 1}, {over, http.StatusRequestHeaderFieldsTooLarge, 0}} {
		conn, err := net.Dial("tcp", plain.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		go func() { _, _ = io.WriteString(conn, "GET /"+strings.Repeat("a", c.n-1)+" HTTP/1.1\r\nHost: x\r\n\r\n") }()
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatalf("HTTP/1.1，%d 字节 = %v", c.n, err)
		}
		_, _ = resp.Body.Close(), conn.Close()
		check(fmt.Sprintf("HTTP/1.1，%d 字节", c.n), resp.StatusCode, c.status, c.handled)
	}

	const headers, goAway = 1, 7
	for _, c := range []struct{ n, frame, handled int }{{fits, headers, 1}, {over, goAway, 0}} {
		conn := openH2(t, srv)
		head := []byte{0x82, 0x87, 0x01, 1, 'x', 0x04, 0x7f} // GET、https、主机名 x、path；path 的长度每个字节写 7 位
		for v := c.n - 127; ; v >>= 7 {
			if v < 128 {
				head = append(head, byte(v)) //nolint:gosec // 小于 128
				break
			}
			head = append(head, byte(v&127|128)) //nolint:gosec // 只取低 7 位
		}
		head = append(append(head, '/'), strings.Repeat("a", c.n-1)...)
		out := append([]byte(h2Preface), h2Frame(4, 0, 0, nil)...)
		for kind, flags := byte(headers), byte(1); len(head) > 0; kind, flags = 9, 0 { // HEADERS，后面接 CONTINUATION
			part := head[:min(len(head), 16<<10)]
			if head = head[len(part):]; len(head) == 0 {
				flags |= 4
			}
			out = append(out, h2Frame(kind, flags, 1, part)...)
		}
		go func() { _, _ = conn.Write(out) }()
		_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		var got int // 收到响应头或者 GOAWAY 为止
		for got != headers && got != goAway {
			var h [9]byte
			if _, err := io.ReadFull(conn, h[:]); errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("HTTP/2，%d 字节：一直没有回应", c.n)
			} else if err != nil { // 没来得及读到 GOAWAY 就断了
				got = goAway
				break
			}
			got = int(h[3])
			_, _ = io.CopyN(io.Discard, conn, int64(binary.BigEndian.Uint32(h[:])>>8))
		}
		check(fmt.Sprintf("HTTP/2，%d 字节", c.n), got, c.frame, c.handled)
	}
}
