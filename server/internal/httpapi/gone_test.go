package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

// logLines 收日志，一条一项。
type logLines chan string

func (l logLines) Write(p []byte) (int, error) {
	select {
	case l <- string(p):
	default: // 满了就丢：slog 换回来以后，标准库的 log 还会写到这里
	}
	return len(p), nil
}

// 客户端自己断开的，访问日志记 499 和原因；对方还在等、是我们没做成的，和请求体到时间没收完的，照旧是 500。
func TestClientGone(t *testing.T) {
	lines := make(logLines, 10)
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(lines, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	fail := func(c *gin.Context, err error) {
		if !ClientGone(c, err) {
			c.String(http.StatusInternalServerError, "出错了")
		}
	}
	gone := func(c *gin.Context) bool {
		select {
		case <-c.Request.Context().Done():
			return true
		case <-time.After(5 * time.Second):
			return false
		}
	}
	started := make(chan struct{}, 1) // /read 开始处理了：早于这时断开的，服务端可能都没收到请求
	srv := httptest.NewUnstartedServer(nil)
	srv.Config = NewServer(newRouter(300*time.Millisecond, func(r *gin.Engine) {
		r.POST("/read", func(c *gin.Context) {
			started <- struct{}{}
			_, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
			if err == nil {
				err = io.ErrUnexpectedEOF // 请求体收全了，是别处读到一半
			}
			fail(c, err)
		})
		r.POST("/lost", func(c *gin.Context) {
			started <- struct{}{}
			_, _ = io.Copy(io.Discard, c.Request.Body)
			fail(c, errors.New("查询被取消")) // 收请求体的错误没有带出来
		})
		r.GET("/wait", func(c *gin.Context) {
			gone(c)
			fail(c, errors.New("查询被取消"))
		})
		r.GET("/send", func(c *gin.Context) {
			c.String(http.StatusOK, "开头")
			c.Writer.Flush()
			gone(c)
			fail(c, errors.New("写不出去"))
		})
	}))
	srv.Start()
	t.Cleanup(srv.Close)

	const half, whole = "POST /read HTTP/1.1\r\nHost: x\r\nContent-Length: 100\r\n\r\n1", "POST /read HTTP/1.1\r\nHost: x\r\nContent-Length: 1\r\n\r\n1"
	for _, x := range []struct {
		name, send string
		then       func(conn *net.TCPConn)
		want       float64
		err        string
	}{
		{"传到一半关掉", half, func(conn *net.TCPConn) {
			<-started
			_ = conn.Close()
		}, StatusClientGone, "unexpected EOF"},
		{"传到一半重置", half, func(conn *net.TCPConn) {
			<-started
			_ = conn.SetLinger(0)
			_ = conn.Close()
		}, StatusClientGone, ""},
		{"传到一半不动", half, func(*net.TCPConn) { <-started }, http.StatusInternalServerError, ""},
		{"传到一半不动，报的是别的错", strings.Replace(half, "/read", "/lost", 1), func(*net.TCPConn) { <-started }, http.StatusInternalServerError, ""},
		{"传完了，是我们出错", whole, func(*net.TCPConn) { <-started }, http.StatusInternalServerError, ""},
		{"没等到响应", "GET /wait HTTP/1.1\r\nHost: x\r\n\r\n", func(conn *net.TCPConn) { _ = conn.Close() }, StatusClientGone, "查询被取消"},
		{"响应收到一半", "GET /send HTTP/1.1\r\nHost: x\r\n\r\n", func(conn *net.TCPConn) {
			_, _ = conn.Read(make([]byte, 1))
			_ = conn.Close()
		}, StatusClientGone, "写不出去"},
	} {
		conn, err := net.Dial("tcp", srv.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(conn, x.send); err != nil {
			t.Fatal(err)
		}
		x.then(conn.(*net.TCPConn))
		var v struct {
			Msg    string  `json:"msg"`
			Level  string  `json:"level"`
			Status float64 `json:"status"`
			Err    string  `json:"err"`
		}
		select {
		case line := <-lines:
			if err := json.Unmarshal([]byte(line), &v); err != nil {
				t.Fatalf("不是 JSON：%s", line)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s：没有访问日志", x.name)
		}
		level := "INFO"
		if x.want == http.StatusInternalServerError {
			level = "WARN"
		}
		if v.Msg != "请求" || v.Level != level || v.Status != x.want || (v.Err != "") != (x.want == StatusClientGone) || x.err != "" && v.Err != x.err {
			t.Errorf("%s = %+v，状态应为 %v，原因应为 %q", x.name, v, x.want, x.err)
		}
		_ = conn.Close()
	}
}

// 我们自己先超时、对方等不下去才断开的，照旧算我们出错。
func TestClientGoneAfterTimeout(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for err, want := range map[error]bool{
		errors.New("查询被取消"):      true,
		context.Canceled:         true,
		context.DeadlineExceeded: false,
		os.ErrDeadlineExceeded:   false,
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
		if got := ClientGone(c, fmt.Errorf("查询：%w", err)); got != want {
			t.Errorf("%v = %v，应为 %v", err, got, want)
		}
	}
}

// 说了先等答复（Expect: 100-continue）的，不等它发内容就答复。CI 用的 Go 1.25 按 Request.Body 的类型决定等不等，换了类型就要等到期限；
// 新的 Go 不看类型，所以另外核对中间件没有换掉它。
func TestExpectContinue(t *testing.T) {
	var original io.ReadCloser
	r := NewRouter(func(r *gin.Engine) {
		r.POST("/refuse", func(c *gin.Context) {
			if c.Request.Body != original {
				t.Errorf("请求体换成了 %T", c.Request.Body)
			}
			WriteError(c, http.StatusForbidden, protocol.Error{Code: protocol.CodeForbidden})
		})
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		original = req.Body
		r.ServeHTTP(w, req)
	}))
	t.Cleanup(srv.Close)
	for path, want := range map[string]int{"/refuse": http.StatusForbidden, "/nope": http.StatusNotFound} {
		conn, err := net.Dial("tcp", srv.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second)) // 比 bodyTimeout 短得多
		_, _ = io.WriteString(conn, "POST "+path+" HTTP/1.1\r\nHost: x\r\nContent-Length: 100\r\nExpect: 100-continue\r\n\r\n")
		if resp, err := http.ReadResponse(bufio.NewReader(conn), nil); err != nil {
			t.Errorf("%s 没有答复：%v", path, err)
		} else if _ = resp.Body.Close(); resp.StatusCode != want {
			t.Errorf("%s = %d，应为 %d", path, resp.StatusCode, want)
		}
		_ = conn.Close()
	}
}
