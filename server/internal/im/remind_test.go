package im

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/kv"
	"im/server/internal/protocol"
)

// onceLimiter 让每个对象只通过一次，之后要再等 25 分钟。
type onceLimiter struct {
	mu   sync.Mutex
	used map[string]bool
}

func (l *onceLimiter) AllowN(ctx context.Context, name, subject string, lim kv.Limit, _ int, now time.Time) (bool, time.Duration, error) {
	return l.Allow(ctx, name, subject, lim, now)
}

func (*onceLimiter) Refund(context.Context, string, string, kv.Limit, time.Time) error { return nil }

func (l *onceLimiter) Allow(_ context.Context, name, subject string, _ kv.Limit, _ time.Time) (bool, time.Duration, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.used[name+subject] {
		return false, 25 * time.Minute, nil
	}
	l.used[name+subject] = true
	return true, 0, nil
}

func TestRemind(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	e.push.online = map[int64]bool{3: true}
	e.dir.disabled[5] = true
	g := newGroup(t, e.svc.store, 1, 2, 3, 4, 5)
	for i, uid := range []int64{1, 1, 2, 1} { // 第 1 到 4 条
		if _, err := e.send(uid, g, i+1, "text", `{"text":"第`+strconv.Itoa(i+1)+`条"}`); err != nil {
			t.Fatal(err)
		}
	}
	e.svc.limiter = &onceLimiter{used: map[string]bool{}} // 发完再换：发消息也走限频
	e.exec(t, "UPDATE conversation_members SET read_seq = 1 WHERE conv_id = ? AND user_id = 2", g)
	e.exec(t, "INSERT INTO conversation_members (conv_id, user_id, role, status, joined_seq, joined_at) VALUES (?, 6, 'member', 'active', 1, ?)", g, t0)
	remind := func(n int, ids ...int64) (*protocol.MsgRemindResponse, error) {
		return e.svc.Remind(ctx, 1, g, testID(n).String(), protocol.MsgRemindRequest{UserIDs: ids})
	}

	// 未读的人：已读的 2、停用的 5、之后才入群的 6 和发送者本人都不算；只推给在线的。
	e.push.pushes = nil
	r, err := remind(1)
	if err != nil || !slices.Equal(r.UserIDs, []int64{3, 4}) || r.OnlineCount != 1 {
		t.Fatalf("remind = %+v %v", r, err)
	}
	if p := e.push.pushes; len(p) != 1 || !slices.Equal(p[0].users, []int64{3, 4}) || p[0].d != (protocol.MsgRemindEvent{
		Kind: protocol.EventMsgRemind, ConvID: g, MsgID: testID(1).String(), Seq: 1,
		Sender: protocol.UserRef{ID: 1, DisplayName: "用户1"}, Summary: "第1条"}) {
		t.Errorf("push = %+v", p)
	}
	_, err = remind(1) // 30 分钟内再提醒
	if fe := (*Error)(nil); !errors.As(err, &fe) || fe.Body.Code != protocol.CodeRateLimited || fe.Body.Details["retry_after"] != 1500 {
		t.Errorf("retry = %+v", err)
	}
	if r, err := remind(2, 2, 4, 99); err != nil || !slices.Equal(r.UserIDs, []int64{2, 4}) { // 只提醒请求里的
		t.Errorf("filtered = %+v %v", r, err)
	}
	// 没有要提醒的人时不计入 30 分钟。
	e.exec(t, "UPDATE conversation_members SET read_seq = 4 WHERE conv_id = ?", g)
	if r, err := remind(4); err != nil || r.UserIDs == nil || len(r.UserIDs) != 0 {
		t.Errorf("nobody = %+v %v", r, err)
	}
	e.exec(t, "UPDATE conversation_members SET read_seq = 0 WHERE conv_id = ? AND user_id = 3", g)
	if r, err := remind(4); err != nil || !slices.Equal(r.UserIDs, []int64{3}) {
		t.Errorf("after nobody = %+v %v", r, err)
	}

	_, err = remind(3) // 不是自己发的
	wantCode(t, err, protocol.CodeForbidden)
	_, err = e.svc.Remind(ctx, 1, g, "x", protocol.MsgRemindRequest{})
	wantCode(t, err, protocol.CodeNotFound)
	e.exec(t, "UPDATE messages SET recalled_at = ? WHERE conv_id = ? AND seq = 2", t0, g)
	_, err = remind(2)
	wantCode(t, err, protocol.CodeInvalidRequest)
	e.svc.now = func() time.Time { return t0.Add(3*24*time.Hour + time.Second) }
	_, err = remind(1)
	wantCode(t, err, protocol.CodeConvRemindExpired)
	d, _, err := e.svc.Direct(ctx, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.Remind(ctx, 1, d.ID, testID(1).String(), protocol.MsgRemindRequest{})
	wantCode(t, err, protocol.CodeInvalidRequest)
}

func TestFiles(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	g := newGroup(t, e.svc.store, 1, 2)
	for i, kind := range []string{"text", "file", "text", "file", "file"} { // 第 2、4、5 条是文件，第 5 条撤回
		content := `{"text":"字"}`
		if kind == "file" {
			content = `{"file":{"id":` + strconv.Itoa(i+1) + `,"name":"f.txt","size":3,"mime":"text/plain"}}`
		}
		if _, _, err := e.svc.store.Append(ctx, Message{ConvID: g, ID: testID(i + 1), SenderKind: protocol.SenderUser, SenderID: 2,
			Kind: kind, Content: json.RawMessage(content), HLC: 1, CreatedAt: t0, Origin: protocol.MsgOriginOnline}, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	e.exec(t, "UPDATE messages SET recalled_at = ? WHERE conv_id = ? AND seq = 5", t0, g)
	r, err := e.svc.Files(ctx, 1, g, protocol.ConvFilesQuery{Limit: 1})
	if err != nil || len(r.Items) != 1 || r.Items[0].Seq != 4 || r.Items[0].File.ID != 4 || r.Items[0].MsgID != testID(4).String() || r.NextCursor != "4" {
		t.Fatalf("page 1 = %+v %v", r, err)
	}
	if r, err = e.svc.Files(ctx, 1, g, protocol.ConvFilesQuery{Limit: 1, Cursor: "4"}); err != nil || len(r.Items) != 1 ||
		r.Items[0].Seq != 2 || r.NextCursor != "" {
		t.Errorf("page 2 = %+v %v", r, err)
	}
	e.exec(t, "INSERT INTO conversation_members (conv_id, user_id, role, status, joined_seq, joined_at) VALUES (?, 3, 'member', 'active', 3, ?)", g, t0)
	if r, err = e.svc.Files(ctx, 3, g, protocol.ConvFilesQuery{}); err != nil || len(r.Items) != 1 || r.Items[0].Seq != 4 {
		t.Errorf("new member = %+v %v", r, err)
	}
	for _, q := range []protocol.ConvFilesQuery{{Cursor: "x"}, {Limit: 201}} {
		_, err = e.svc.Files(ctx, 1, g, q)
		wantCode(t, err, protocol.CodeInvalidRequest)
	}

	e.svc.limiter = &onceLimiter{used: map[string]bool{}}
	e.exec(t, "UPDATE messages SET hlc = ? WHERE conv_id = ? AND seq = 3", t0.UnixMilli()<<16, g)
	router := gin.New()
	login := func(c *gin.Context) { id, _ := strconv.ParseInt(c.GetHeader("X-User"), 10, 64); c.Set("uid", id) }
	NewHandler(e.svc, login, func(c *gin.Context) int64 { return c.GetInt64("uid") }).Register(router)
	base := "/api/v1/convs/" + strconv.FormatInt(g, 10)
	for _, tc := range []struct {
		method, path string
		code         int
		retry        string
	}{
		{"GET", base + "/files?limit=x", http.StatusBadRequest, ""},
		{"GET", base + "/files?limit=2", http.StatusOK, ""},
		{"POST", base + "/messages/" + testID(3).String() + "/remind", http.StatusOK, ""},
		{"POST", base + "/messages/" + testID(3).String() + "/remind", http.StatusTooManyRequests, "1500"},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("X-User", "2")
		router.ServeHTTP(w, req)
		if w.Code != tc.code || w.Header().Get("Retry-After") != tc.retry {
			t.Errorf("%s %s = %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
}
