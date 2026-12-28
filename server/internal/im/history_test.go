package im

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

func seqsOf(items []protocol.Message) []int64 {
	out := []int64{}
	for _, m := range items {
		out = append(out, m.Seq)
	}
	return out
}

// 一页编码后超过 1 MB 就截断，剩下的下一页取；一条也要返回。限频按人计。
func TestPageBytes(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	g := newGroup(t, e.svc.store, 1, 2)
	const n = 60
	long := strings.Repeat("<", 5000) // 编码后每个 6 字节，一条约 30 KB
	for i := 1; i <= n; i++ {
		if _, err := e.send(1, g, i, "text", `{"text":"`+long+`"}`); err != nil {
			t.Fatal(err)
		}
	}
	size := func(v any, items int) {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil || items == 0 || len(b) > pageBytes+200 {
			t.Errorf("一页 %d 条，%d 字节，%v", items, len(b), err)
		}
	}
	var got []int64
	for after, more := int64(0), true; more; {
		r, err := e.svc.SyncMsgs(ctx, 2, protocol.SyncMsgsRequest{ConvID: g, AfterSeq: after})
		if err != nil {
			t.Fatal(err)
		}
		size(r, len(r.Items))
		got, more = append(got, seqsOf(r.Items)...), r.HasMore
		after = got[len(got)-1]
	}
	if len(got) != n || got[0] != 1 || got[n-1] != n {
		t.Errorf("补齐到 %v", got)
	}
	got = nil
	for before, more := int64(0), true; more; {
		r, err := e.svc.History(ctx, 2, g, before, historyMax)
		if err != nil {
			t.Fatal(err)
		}
		size(r, len(r.Items))
		got, more = append(seqsOf(r.Items), got...), r.HasMore
		before = got[0]
	}
	if len(got) != n || got[0] != 1 || got[n-1] != n {
		t.Errorf("往前翻到 %v", got)
	}

	// 按 ID 取也一样，剩下的按剩下的 ID 接着取。
	var ids []MsgID
	for i := 1; i <= n; i++ {
		ids = append(ids, testID(i))
	}
	got = nil
	for more := true; more; {
		r, err := e.svc.MessagesByID(ctx, 2, g, ids[len(got):])
		if err != nil {
			t.Fatal(err)
		}
		size(r, len(r.Items))
		got, more = append(got, seqsOf(r.Items)...), r.HasMore
	}
	if len(got) != n || got[0] != 1 || got[n-1] != n {
		t.Errorf("按 ID 取到 %v", got)
	}

	huge := protocol.Message{Content: json.RawMessage(`"` + strings.Repeat("x", pageBytes) + `"`)}
	if k, err := fitPage(3, func(int) protocol.Message { return huge }); k != 1 || err != nil {
		t.Errorf("一条就超过时返回 %d 条，%v", k, err)
	}

	deny := &denyLimiter{}
	e.svc.limiter = deny
	_, err := e.svc.SyncMsgs(ctx, 2, protocol.SyncMsgsRequest{ConvID: g})
	wantCode(t, err, protocol.CodeRateLimited)
	if deny.got != "sync.msgs 2 2000 次 / 1m0s" {
		t.Errorf("限频 = %s", deny.got)
	}
	_, err = e.svc.SyncConvs(ctx, 2)
	wantCode(t, err, protocol.CodeRateLimited)
	if deny.got != "sync.convs 2 120 次 / 1m0s" {
		t.Errorf("限频 = %s", deny.got)
	}
	router := gin.New()
	NewHandler(e.svc, func(*gin.Context) {}, func(*gin.Context) int64 { return 2 }).Register(router)
	for _, query := range []string{"", "?msg_ids=" + testID(1).String()} { // 两种合计
		deny.got = ""
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/convs/"+strconv.FormatInt(g, 10)+"/messages"+query, nil))
		if w.Code != http.StatusTooManyRequests || deny.got != "conv.history 2 600 次 / 1m0s" {
			t.Errorf("历史%s = %d，限频 = %s", query, w.Code, deny.got)
		}
	}
}

// 从库里分批取：内容够 1 MB 就不再取；多取的一条只用来看后面还有没有。
func TestReadPage(t *testing.T) {
	for _, tc := range []struct {
		name            string
		have, each, n   int
		items, readMost int
		more            bool
	}{
		{"小消息取满一页", 500, 100, 200, 200, 201, true},
		{"正好取完", 200, 100, 200, 200, 200, false},
		{"正好取完一批", 50, 100, 200, 50, 50, false},
		{"没有消息", 0, 100, 200, 0, 0, false},
		{"大消息只取一批", 500, 200 << 10, 200, 49, 50, true},
		{"大消息刚好一批", 50, 200 << 10, 200, 49, 50, true},
		{"一条", 500, 2 << 20, 1, 1, 2, true},
	} {
		content, read := json.RawMessage(strings.Repeat("x", tc.each)), 0
		out, more, err := readPage(tc.n, func(last *Message, n int) (batch []Message, _ error) {
			if (last == nil) != (read == 0) || last != nil && last.Seq != int64(read) {
				t.Errorf("%s：读了 %d 条以后从 %v 接着取", tc.name, read, last)
			}
			for ; len(batch) < n && read < tc.have; read++ {
				batch = append(batch, Message{Seq: int64(read + 1), Content: content})
			}
			return batch, nil
		})
		if err != nil || len(out) != tc.items || more != tc.more || read != tc.readMost {
			t.Errorf("%s = %d 条，还有 %v，读了 %d 条，%v", tc.name, len(out), more, read, err)
		}
	}
}

func TestSyncMsgsAndHistory(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	g := newGroup(t, e.svc.store, 1, 2)
	for i := 1; i <= 5; i++ {
		if _, err := e.send(1, g, i, "text", `{"text":"第`+strconv.Itoa(i)+`条"}`); err != nil {
			t.Fatal(err)
		}
	}
	// 3 在第 3 条之后入群，2 在第 4 条之后退群，第 5 条已撤回。
	e.exec(t, "INSERT INTO conversation_members (conv_id, user_id, role, status, joined_seq, joined_at) VALUES (?, 3, 'member', 'active', 3, ?)", g, t0)
	e.exec(t, "UPDATE conversation_members SET status = 'left', left_seq = 4 WHERE conv_id = ? AND user_id = 2", g)
	e.exec(t, "UPDATE messages SET recalled_at = ?, recalled_by = 1, recalled_by_kind = 'user' WHERE conv_id = ? AND seq = 5", t0, g)

	sync := func(uid, after int64, limit int) *protocol.SyncMsgsResponse {
		t.Helper()
		r, err := e.svc.SyncMsgs(ctx, uid, protocol.SyncMsgsRequest{ConvID: g, AfterSeq: after, Limit: limit})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	// 按页补齐缺口：has_more 时用最后一条的序号继续拉。
	if r := sync(1, 1, 2); !slices.Equal(seqsOf(r.Items), []int64{2, 3}) || !r.HasMore {
		t.Errorf("第一页 = %v %v", seqsOf(r.Items), r.HasMore)
	}
	r := sync(1, 3, 0)
	if !slices.Equal(seqsOf(r.Items), []int64{4, 5}) || r.HasMore {
		t.Errorf("第二页 = %v %v", seqsOf(r.Items), r.HasMore)
	}
	if last := r.Items[1]; last.Content != nil || last.Recalled == nil || last.Recalled.By != 1 {
		t.Errorf("撤回的消息 = %+v", last)
	}
	// 新成员拉不到入群前的消息；退群的人只到 left_seq。
	if r := sync(3, 0, 0); !slices.Equal(seqsOf(r.Items), []int64{4, 5}) {
		t.Errorf("新成员 = %v", seqsOf(r.Items))
	}
	if r := sync(2, 0, 0); !slices.Equal(seqsOf(r.Items), []int64{1, 2, 3, 4}) {
		t.Errorf("退群的人 = %v", seqsOf(r.Items))
	}
	if r := sync(1, 5, 0); r.Items == nil || len(r.Items) != 0 {
		t.Errorf("没有新消息时 items 是空数组：%#v", r.Items)
	}
	for _, req := range []protocol.SyncMsgsRequest{{ConvID: g, Limit: 201}, {ConvID: g, AfterSeq: -1}, {}} {
		_, err := e.svc.SyncMsgs(ctx, 1, req)
		wantCode(t, err, protocol.CodeInvalidRequest)
	}
	_, err := e.svc.SyncMsgs(ctx, 9, protocol.SyncMsgsRequest{ConvID: g})
	wantCode(t, err, protocol.CodeNotFound)

	// 向上翻历史。
	for _, tc := range []struct {
		uid, before int64
		limit       int
		want        []int64
		more        bool
	}{
		{1, 0, 2, []int64{4, 5}, true},
		{1, 4, 0, []int64{1, 2, 3}, false},
		{3, 0, 0, []int64{4, 5}, false},
		{2, 0, 0, []int64{1, 2, 3, 4}, false},
		{2, 100, 2, []int64{3, 4}, true},
	} {
		h, err := e.svc.History(ctx, tc.uid, g, tc.before, tc.limit)
		if err != nil || !slices.Equal(seqsOf(h.Items), tc.want) || h.HasMore != tc.more {
			t.Errorf("history %+v = %v %v %v", tc, seqsOf(h.Items), h.HasMore, err)
		}
	}
	// 按 ID 取：别的会话的、入群前的略过。
	other := newGroup(t, e.svc.store, 1, 3)
	if _, err := e.send(1, other, 6, "text", `{"text":"别的群"}`); err != nil {
		t.Fatal(err)
	}
	h, err := e.svc.MessagesByID(ctx, 3, g, []MsgID{testID(4), testID(1), testID(6)})
	if err != nil || !slices.Equal(seqsOf(h.Items), []int64{4}) || h.HasMore {
		t.Errorf("by id = %v %v", seqsOf(h.Items), err)
	}

	gin.SetMode(gin.TestMode)
	router := gin.New()
	login := func(c *gin.Context) { id, _ := strconv.ParseInt(c.GetHeader("X-User"), 10, 64); c.Set("uid", id) }
	NewHandler(e.svc, login, func(c *gin.Context) int64 { return c.GetInt64("uid") }).Register(router)
	base := "/api/v1/convs/" + strconv.FormatInt(g, 10) + "/messages"
	many := strings.Repeat(testID(1).String()+",", 50) + testID(2).String()
	for _, tc := range []struct {
		user, query string
		code, n     int
	}{
		{"1", "?limit=2", http.StatusOK, 2},
		{"1", "?msg_ids=" + testID(4).String() + "," + testID(1).String(), http.StatusOK, 2},
		{"1", "?before_seq=0", http.StatusBadRequest, 0},
		{"1", "?limit=201", http.StatusBadRequest, 0},
		{"1", "?limit=x", http.StatusBadRequest, 0},
		{"1", "?msg_ids=abc", http.StatusBadRequest, 0},
		{"1", "?msg_ids=" + testID(1).String() + "&limit=2", http.StatusBadRequest, 0},
		{"1", "?msg_ids=" + many, http.StatusBadRequest, 0},
		{"9", "", http.StatusNotFound, 0},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", base+tc.query, nil)
		req.Header.Set("X-User", tc.user)
		router.ServeHTTP(w, req)
		var body protocol.ConvHistoryResponse
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if w.Code != tc.code || tc.code == http.StatusOK && len(body.Items) != tc.n {
			t.Errorf("%s %.60s = %d %s", tc.user, tc.query, w.Code, w.Body.String())
		}
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/convs/abc/messages", nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("abc = %d", w.Code)
	}
}
