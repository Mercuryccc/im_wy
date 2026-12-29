package httpapi

import (
	"encoding/binary"
	"io"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// HTTP/2：浏览器给点链接的下载标最高的优先级，比接口高一级。服务端不按它来，一直轮流发，同一条连接上有下载时别的接口不会变慢。
func TestIgnorePriority(t *testing.T) {
	const size = 256 << 10 // 接口一次写完，每帧发 16 KB
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/file", func(c *gin.Context) {
		for c.Request.Context().Err() == nil {
			if _, err := c.Writer.Write(make([]byte, 1<<20)); err != nil {
				return
			}
		}
	})
	r.GET("/json", func(c *gin.Context) { _, _ = c.Writer.Write(make([]byte, size)) })
	srv := httptest.NewUnstartedServer(nil)
	srv.Config = NewServer(r)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	conn := openH2(t, srv)
	const window = 1<<31 - 1
	out := []byte(h2Preface)
	out = append(out, h2Frame(4, 0, 0, binary.BigEndian.AppendUint32([]byte{0, 4}, window))...) // SETTINGS_INITIAL_WINDOW_SIZE
	out = append(out, h2Frame(8, 0, 0, binary.BigEndian.AppendUint32(nil, window-65535))...)    // WINDOW_UPDATE
	for i, x := range []string{"\x05/file\x00\x08priority\x06u=0, i", "\x05/json\x00\x08priority\x06u=1, i"} {
		out = append(out, h2Frame(1, 5, uint32(2*i+1), []byte("\x82\x87\x01\x01x\x04"+x))...) //nolint:gosec // 序号很小；GET、https、主机名 x、path
	}
	if _, err := conn.Write(out); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	file, api := 0, 0 // 接口的第一帧以后各收了多少
	for api < size {
		var h [9]byte
		if _, err := io.ReadFull(conn, h[:]); err != nil {
			t.Fatalf("接口收了 %d 字节就断了：%v", api, err)
		}
		n, stream := int(binary.BigEndian.Uint32(h[:])>>8), binary.BigEndian.Uint32(h[5:])
		if _, err := io.CopyN(io.Discard, conn, int64(n)); err != nil {
			t.Fatal(err)
		}
		switch {
		case h[3] != 0: // 不是 DATA
		case stream == 3:
			api += n
		case api > 0:
			file += n
		}
	}
	if file > 2*size {
		t.Errorf("接口收 %d 字节的时候，下载收了 %d", api, file)
	}
}
