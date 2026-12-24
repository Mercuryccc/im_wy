package im

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

func TestReadMarkAndWatch(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	e.svc.reads.window = 500 * time.Millisecond // 下面几次上报都落在一个窗口里
	g := newGroup(t, e.svc.store, 1, 2, 3)
	for i := 1; i <= 3; i++ {
		if _, err := e.send(1, g, i, "text", `{"text":"hi"}`); err != nil {
			t.Fatal(err)
		}
	}
	e.exec(t, "UPDATE conversation_members SET status = 'left', left_seq = 2 WHERE conv_id = ? AND user_id = 3", g)
	e.push.pushes = nil

	mark := func(uid, seq int64) *protocol.ReadMarkResponse {
		t.Helper()
		r, err := e.svc.ReadMark(ctx, uid, protocol.ReadMarkRequest{ConvID: g, ReadSeq: seq}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for _, c := range []struct {
		uid, seq int64
		want     protocol.ReadMarkResponse
	}{
		{2, 2, protocol.ReadMarkResponse{ReadSeq: 2, Unread: 1, MaxSeq: 3}},
		{2, 1, protocol.ReadMarkResponse{ReadSeq: 2, Unread: 1, MaxSeq: 3}}, // 只增不减，没变化不推
		{2, 99, protocol.ReadMarkResponse{ReadSeq: 3, MaxSeq: 3}},           // 超过可见的最大序号按最大序号记
		{3, 99, protocol.ReadMarkResponse{ReadSeq: 2, MaxSeq: 2}},           // 已退出的也能记，只到 left_seq
	} {
		if r := mark(c.uid, c.seq); *r != c.want {
			t.Errorf("mark(%d, %d) = %+v", c.uid, c.seq, r)
		}
	}
	var selves []string
	for _, p := range e.push.pushes {
		rp := p.d.(protocol.ReadPush)
		if p.t != protocol.FrameReadPush || rp.Self == nil || rp.Members != nil {
			t.Fatalf("push = %+v", p)
		}
		selves = append(selves, fmt.Sprintf("%d:%d/%d+%d", p.users[0], rp.Self.ReadSeq, rp.Self.MaxSeq, rp.Self.Unread))
	}
	if !slices.Equal(selves, []string{"2:2/3+1", "2:3/3+0", "3:2/2+0"}) {
		t.Errorf("self pushes = %v", selves)
	}
	for _, req := range []protocol.ReadMarkRequest{{}, {ConvID: g, ReadSeq: -1}} {
		_, err := e.svc.ReadMark(ctx, 2, req, nil)
		wantCode(t, err, protocol.CodeInvalidRequest)
	}
	_, err := e.svc.ReadMark(ctx, 9, protocol.ReadMarkRequest{ConvID: g, ReadSeq: 1}, nil)
	wantCode(t, err, protocol.CodeNotFound)

	// 两次变化合并成一次推送；已退出的人的变化不推给别人。
	deadline := time.Now().Add(5 * time.Second)
	for {
		e.push.mu.Lock()
		n := len(e.push.watched)
		e.push.mu.Unlock()
		if n > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	e.push.mu.Lock()
	watched := slices.Clone(e.push.watched)
	e.push.mu.Unlock()
	if len(watched) != 1 {
		t.Fatalf("watched = %d", len(watched))
	}
	w := watched[0]
	if d, ok := w.build(1); !ok || w.t != protocol.FrameReadPush || w.conv != g ||
		!slices.Equal(d.(protocol.ReadPush).Members, []protocol.ReadMember{{UserID: 2, ReadSeq: 3}}) {
		t.Errorf("to 1 = %+v %v", d, ok)
	}
	for _, uid := range []int64{2, 3, 9} { // 自己的不推，不在会话中的不推
		if d, ok := w.build(uid); ok {
			t.Errorf("to %d = %+v", uid, d)
		}
	}

	for _, tc := range []struct {
		uid, conv int64
		code      string
	}{{1, g, ""}, {1, 0, ""}, {1, -1, protocol.CodeInvalidRequest}, {9, g, protocol.CodeNotFound}, {3, g, protocol.CodeNotMember}} {
		err := e.svc.CanWatch(ctx, tc.uid, tc.conv)
		if tc.code != "" {
			wantCode(t, err, tc.code)
		} else if err != nil {
			t.Errorf("watch %+v = %v", tc, err)
		}
	}

	r, err := e.svc.Reads(ctx, 1, g)
	if err != nil || !slices.Equal(r.Items, []protocol.ConvMemberRead{{UserID: 1}, {UserID: 2, ReadSeq: 3}}) {
		t.Errorf("reads = %+v %v", r, err)
	}
	router := gin.New()
	login := func(c *gin.Context) { id, _ := strconv.ParseInt(c.GetHeader("X-User"), 10, 64); c.Set("uid", id) }
	NewHandler(e.svc, login, func(c *gin.Context) int64 { return c.GetInt64("uid") }).Register(router)
	for user, code := range map[string]int{"1": http.StatusOK, "3": http.StatusForbidden, "9": http.StatusNotFound} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/api/v1/convs/"+strconv.FormatInt(g, 10)+"/reads", nil)
		req.Header.Set("X-User", user)
		router.ServeHTTP(w, req)
		if w.Code != code {
			t.Errorf("reads as %s = %d %s", user, w.Code, w.Body.String())
		}
	}
}
