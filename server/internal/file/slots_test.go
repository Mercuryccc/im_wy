package file

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/db"
	"im/server/internal/protocol"
	"im/server/internal/ratelimit/ratelimittest"
)

// 收藏、上传会话被别的操作锁着时，同一人同时发很多个请求：只有 6 个在等，其余马上拒绝，占不满数据库连接，别人照常用。
func TestLockedWrites(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	conv := e.group(t, map[int64]string{1: "active"})
	upload := func(name string) string {
		return fmt.Sprintf(`{"name":%q,"size":10,"sha256":%q,"purpose":"chat","conv_id":%d}`, name, sha(3), conv)
	}
	up, _, err := e.svc.CreateUpload(ctx, 1, protocol.UploadCreateRequest{Name: "a.zip", Size: 10, SHA256: sha(3), Purpose: "chat", ConvID: conv})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := parseUploadID(up.UploadID)
	var ids []string
	for i := range 300 {
		e.exec(t, "INSERT INTO user_stickers (id, user_id, blob_id, file_id, width, height, position, created_at) VALUES (?, 1, UUID_TO_BIN(UUID()), ?, 1, 1, ?, ?)", i+1, i+1, i, t0)
		ids = append(ids, strconv.Itoa(300-i))
	}
	r := gin.New()
	h := NewHandler(e.svc, func(*gin.Context) {}, func(c *gin.Context) (int64, string, []byte) {
		id, _ := strconv.ParseInt(c.GetHeader("X-User"), 10, 64)
		return id, "dv_1", nil
	})
	h.SetLimiter(ratelimittest.New())
	h.Register(r)
	call := func(uid, method, path, body string) int {
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		req.Header.Set("X-User", uid)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}
	e.conn.SetMaxOpenConns(10)
	for _, c := range []struct {
		name, method, path, body string
		ok                       int
		lock                     func(*db.Queries) error
	}{
		{"表情排序", "PUT", "/stickers/order", `{"ids":[` + strings.Join(ids, ",") + `]}`, 204, func(q *db.Queries) error { _, err := q.LockStickers(ctx, 1); return err }},
		{"换名称再创建", "POST", "/files/uploads", upload("b.zip"), 200, func(q *db.Queries) error { _, err := q.LockUpload(ctx, raw); return err }},
		{"取消上传", "DELETE", "/files/uploads/" + up.UploadID, "", 204, func(q *db.Queries) error { _, err := q.LockUpload(ctx, raw); return err }},
	} {
		t.Run(c.name, func(t *testing.T) {
			tx, err := e.conn.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			if err := c.lock(db.New(tx)); err != nil {
				t.Fatal(err)
			}
			const n = 60
			codes, got := make(chan int, n), map[int]int{}
			for range n {
				go func() { codes <- call("1", c.method, c.path, c.body) }()
			}
			wait := func(k int) {
				t.Helper()
				for range k {
					select {
					case code := <-codes:
						got[code]++
					case <-time.After(10 * time.Second):
						t.Fatalf("一直没有返回，已经返回的 %v", got)
					}
				}
			}
			if wait(n - 6); got[429] != n-6 {
				t.Fatalf("锁着的时候返回 %v", got)
			}
			if code := call("2", "GET", "/stickers", ""); code != 200 {
				t.Errorf("别人取列表 = %d", code)
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			if wait(6); got[c.ok] != 6 {
				t.Errorf("一共返回 %v", got)
			}
		})
	}
	rows, err := e.conn.Query("SELECT id, position FROM user_stickers WHERE user_id = 1 ORDER BY position")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	i := 0
	for ; rows.Next(); i++ {
		var id string
		var pos int
		if err := rows.Scan(&id, &pos); err != nil || pos != i || id != ids[i] {
			t.Fatalf("第 %d 个是 %s（位置 %d），应为 %s：%v", i, id, pos, ids[i], err)
		}
	}
	if err := rows.Err(); err != nil || i != 300 {
		t.Errorf("%d 个收藏，%v", i, err)
	}
}
