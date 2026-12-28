package file

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

type logLines chan string

func (l logLines) Write(p []byte) (int, error) {
	select {
	case l <- string(p):
	default: // 满了就丢：slog 换回来以后，标准库的 log 还会写到这里
	}
	return len(p), nil
}

// 分块传到一半、下载到一半时客户端断开：访问日志记 499，没有别的日志；断开的那一块重传就行。
func TestHTTPClientGone(t *testing.T) {
	e := newEnv(t)
	lines := make(logLines, 100)
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(lines, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	e.svc.log, e.svc.kv, e.svc.auditor = slog.Default(), memKV{}, &recAuditor{}
	h := e.router()
	srv := httptest.NewUnstartedServer(h)
	srv.Config.ConnContext = func(ctx context.Context, conn net.Conn) context.Context {
		_ = conn.(*net.TCPConn).SetWriteBuffer(16 << 10) // 免得还没断开，整个文件就都写进系统的缓冲了
		return ctx
	}
	srv.Start()
	t.Cleanup(srv.Close)
	// cut 发出 request，收到 want 个字节以后断开，返回这个请求的日志
	cut := func(request string, want int) string {
		t.Helper()
		conn, err := net.Dial("tcp", srv.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.(*net.TCPConn).SetReadBuffer(4 << 10)
		if _, err := io.WriteString(conn, request); err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(conn, make([]byte, want)); err != nil {
			t.Fatal(err)
		}
		_ = conn.Close()
		select {
		case line := <-lines:
			return line
		case <-time.After(10 * time.Second):
			t.Fatal("没有访问日志")
			return ""
		}
	}
	gone := func(name, line string) {
		t.Helper()
		var v struct {
			Msg    string `json:"msg"`
			Status int    `json:"status"`
		}
		if err := json.Unmarshal([]byte(line), &v); err != nil || v.Msg != "请求" || v.Status != 499 {
			t.Errorf("%s = %s", name, line)
		}
	}

	conv := e.group(t, map[int64]string{1: "active"})
	data := randBytes(100 << 10)
	up, _, err := e.svc.CreateUpload(t.Context(), 1, protocol.UploadCreateRequest{Name: "a.bin", Size: int64(len(data)), SHA256: hexSum(data), Purpose: "chat", ConvID: conv})
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/files/uploads/" + up.UploadID + "/chunks/0"
	gone("分块传到一半断开", cut(fmt.Sprintf("PUT %s HTTP/1.1\r\nHost: x\r\nX-User: 1\r\n%s: %s\r\nContent-Length: %d\r\n\r\n%s",
		path, protocol.UploadChunkSHA256Header, hexSum(data), len(data), data[:len(data)/2]), 0))
	if w := do(t, h, "PUT", path, strings.NewReader(string(data)), map[string]string{protocol.UploadChunkSHA256Header: hexSum(data)}); w.Code != http.StatusOK {
		t.Errorf("重传那一块 = %d %s", w.Code, w.Body)
	}
	<-lines

	id := e.file(t, 1, "chat", conv, randBytes(16*SegmentSize))
	e.bind(t, id, conv, 1, false)
	gone("下载到一半断开", cut("GET /api/v1/files/"+strconv.FormatInt(id, 10)+"/download HTTP/1.1\r\nHost: x\r\nX-User: 1\r\n\r\n", 1000))
	if len(lines) != 0 {
		t.Errorf("还有别的日志：%s", <-lines)
	}
}

// 磁盘上的文件坏了，客户端断没断开都要记 ERROR。
func TestCorruptBlobAlwaysLogged(t *testing.T) {
	d := testDisk(t)
	lines := make(logLines, 10)
	svc := New(Config{Disk: d, Log: slog.New(slog.NewJSONHandler(lines, nil))})
	blob, wrapped, err := d.PutBlob(randBytes(SegmentSize + 5))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(d.blobPath(blob)) //nolint:gosec // 测试的临时目录
	raw[len(raw)-1] ^= 1
	if err := os.WriteFile(d.blobPath(blob), raw, 0o600); err != nil { //nolint:gosec // 测试的临时目录
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
	NewHandler(svc, nil, nil).serve(c, "a.bin", blobRef{id: blob, wrapped: wrapped, size: SegmentSize + 5}, "application/pdf", func() {})
	if len(lines) != 1 || !strings.Contains(<-lines, `"level":"ERROR","msg":"输出文件中断"`) {
		t.Error("文件坏了应记一条 ERROR")
	}
}
