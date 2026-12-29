package file

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/httpapi"
	"im/server/internal/protocol"
)

// router 挂上文件接口；请求头 X-User 当作登录用户。
func (e *env) router() http.Handler {
	login := func(c *gin.Context) {
		if c.GetHeader("X-User") == "" {
			httpapi.WriteError(c, http.StatusUnauthorized, protocol.Error{Code: protocol.CodeUnauthorized})
			return
		}
		c.Set("uid", c.GetHeader("X-User"))
		c.Next()
	}
	who := func(c *gin.Context) (int64, string, []byte) {
		n, _ := strconv.ParseInt(c.GetString("uid"), 10, 64)
		return n, "dev-" + c.GetString("uid"), sessionOf(c.GetString("uid"))
	}
	return httpapi.NewRouter(NewHandler(e.svc, login, who).Register)
}

// sessionOf 是用户 uid 的会话 ID；用得到票据的用例先 signIn。
func sessionOf(uid string) []byte { return fmt.Appendf(nil, "%016s", uid) }

func (e *env) signIn(t *testing.T, uid int64) {
	t.Helper()
	id, dev := strconv.FormatInt(uid, 10), "dev-"+strconv.FormatInt(uid, 10)
	hash := sha256.Sum256([]byte(id))
	e.exec(t, "INSERT INTO users (id, username, display_name, password_hash, source, created_at, updated_at) VALUES (?, ?, ?, '', 'manual', ?, ?)", uid, "T"+id, "员工"+id, t0, t0)
	e.exec(t, "INSERT INTO devices (id, user_id, platform, created_at, updated_at) VALUES (?, ?, 'web', ?, ?)", dev, uid, t0, t0)
	e.exec(t, `INSERT INTO sessions (id, device_id, user_id, refresh_hash, expires_at, access_hash, access_expires_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		sessionOf(id), dev, uid, hash[:], t0.Add(time.Hour), hash[:], t0.Add(time.Hour), t0)
}

func do(t *testing.T, h http.Handler, method, path string, body io.Reader, header map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, body)
	if _, ok := header["X-User"]; !ok {
		req.Header.Set("X-User", "1")
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestHTTPUpload(t *testing.T) {
	e := newEnv(t)
	h := e.router()
	conv := e.group(t, map[int64]string{1: "active"})

	w := do(t, h, "GET", "/api/v1/files/policy", nil, nil)
	if w.Code != 200 || w.Body.String() != `{"max_file_size":4294967296,"type_rule":"blacklist","extensions":[],"chunk_size":8388608,"upload_parallel":3}` {
		t.Fatalf("policy = %d %s", w.Code, w.Body)
	}
	data := []byte("会议纪要的正文")
	body, _ := json.Marshal(protocol.UploadCreateRequest{Name: "纪要.txt", Size: int64(len(data)), SHA256: hexSum(data),
		Purpose: "chat", ConvID: conv})
	w = do(t, h, "POST", "/api/v1/files/uploads", bytes.NewReader(body), nil)
	var up protocol.UploadSession
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &up) != nil || up.Status != "uploading" {
		t.Fatalf("创建 = %d %s", w.Code, w.Body)
	}
	if w = do(t, h, "POST", "/api/v1/files/uploads", bytes.NewReader(body), nil); w.Code != http.StatusOK {
		t.Fatalf("再次创建应取回原会话（200），得到 %d", w.Code)
	}
	base := "/api/v1/files/uploads/" + up.UploadID
	if w = do(t, h, "PUT", base+"/chunks/x", bytes.NewReader(data), nil); w.Code != 400 || !strings.Contains(w.Body.String(), `"index":"out_of_range"`) {
		t.Fatalf("序号不是数字 = %d %s", w.Code, w.Body)
	}
	w = do(t, h, "PUT", base+"/chunks/0", bytes.NewReader(data), map[string]string{protocol.UploadChunkSHA256Header: hexSum(data)})
	if w.Code != 200 || w.Body.String() != `{"index":0,"received_count":1,"chunk_count":1}` {
		t.Fatalf("分块 = %d %s", w.Code, w.Body)
	}
	w = do(t, h, "POST", base+"/complete", nil, nil)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &up) != nil || up.File == nil || up.File.Preview.Kind != "text" {
		t.Fatalf("完成 = %d %s", w.Code, w.Body)
	}
	if w = do(t, h, "GET", "/api/v1/files/"+strconv.FormatInt(up.File.ID, 10), nil, nil); w.Code != 200 {
		t.Fatalf("文件信息 = %d %s", w.Code, w.Body)
	}
	if w = do(t, h, "GET", "/api/v1/files/x", nil, nil); w.Code != http.StatusNotFound {
		t.Fatalf("坏 ID = %d", w.Code)
	}
	if w = do(t, h, "DELETE", base, nil, nil); w.Code != http.StatusConflict {
		t.Fatalf("取消已完成的 = %d", w.Code)
	}
	if w = do(t, h, "DELETE", "/api/v1/files/uploads/up_00", nil, nil); w.Code != http.StatusNoContent {
		t.Fatalf("取消不存在的 = %d", w.Code)
	}
	if w = do(t, h, "POST", base+"/proof", strings.NewReader("{"), nil); w.Code != 400 {
		t.Fatalf("坏 JSON = %d", w.Code)
	}

	e.svc.limiter = &denyLimiter{}
	w = do(t, h, "POST", "/api/v1/files/uploads", bytes.NewReader(body), nil)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "2" {
		t.Fatalf("限频 = %d %v", w.Code, w.Header())
	}
}

// 不连数据库：路由能挂上（/uploads/... 和 /{file_id} 不冲突），不碰数据库的请求照常应答。
func TestRoutes(t *testing.T) {
	e := &env{svc: New(Config{Disk: testDisk(t)})}
	h := e.router()
	for path, code := range map[string]int{"/api/v1/files/policy": 200, "/api/v1/files/x": 404, "/api/v1/files/0": 404} {
		if w := do(t, h, "GET", path, nil, nil); w.Code != code {
			t.Errorf("GET %s = %d，应为 %d", path, w.Code, code)
		}
	}
	noLogin := map[string]string{"X-User": ""}
	for path, code := range map[string]int{"/api/v1/files/1/download": 401, "/api/v1/files/1/download?ticket=dt_x": 403} {
		if w := do(t, h, "GET", path, nil, noLogin); w.Code != code {
			t.Errorf("GET %s = %d，应为 %d", path, w.Code, code)
		}
	}
}
