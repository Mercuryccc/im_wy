package im

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

// 合并转发的几条长文字加起来超过检索列的长度，截在完整的字符处，消息照常发出。
func TestForwardLongRecord(t *testing.T) {
	e := newSendEnv(t)
	g := newGroup(t, e.svc.store, 1, 2)
	var ids []string
	for i := range 5 {
		if _, err := e.send(1, g, i+1, "text", `{"text":"`+strings.Repeat("长", 5000)+`"}`); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, testID(i+1).String())
	}
	r, err := e.svc.Forward(context.Background(), 1, g, protocol.ConvForwardRequest{ID: testID(100).String(), MsgIDs: ids, Mode: "merged", TargetConvIDs: []int64{g}})
	if err != nil || r.Items[0].Err != nil {
		t.Fatalf("合并转发 = %s %v", jsonString(r), err)
	}
	var text string
	if err := e.conn.QueryRow("SELECT content_text FROM messages WHERE conv_id = ? AND kind = 'chat_record'", g).Scan(&text); err != nil ||
		len(text) > searchTextMax || len(text) < searchTextMax-3 || !utf8.ValidString(text) {
		t.Errorf("检索文字 %d 字节：%v", len(text), err)
	}
}

func TestForward(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	g := newGroup(t, e.svc.store, 1, 2, 3)
	for i, c := range []struct {
		uid     int64
		content string
	}{{2, `{"text":"大家好","mentions":[1]}`}, {1, `{"text":"收到","quote":{"msg_id":"` + testID(1).String() + `"}}`}, {1, `{"text":"撤回的"}`}} {
		if _, err := e.send(c.uid, g, i+1, "text", c.content); err != nil {
			t.Fatal(err)
		}
	}
	e.exec(t, "UPDATE messages SET recalled_at = ? WHERE conv_id = ? AND seq = 3", t0, g)
	muted, other := newGroup(t, e.svc.store, 3, 1), newGroup(t, e.svc.store, 5, 6)
	e.exec(t, "UPDATE conversations SET mute_all = 1 WHERE id = ?", muted)
	self, _, err := e.svc.SelfConv(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	direct, _, err := e.svc.Direct(ctx, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	ids := func(ns ...int) []string {
		var out []string
		for _, n := range ns {
			out = append(out, testID(n).String())
		}
		return out
	}
	fwd := func(uid, from int64, req int, mode string, msgs []string, targets ...int64) (*protocol.ConvForwardResponse, error) {
		return e.svc.Forward(ctx, uid, from, protocol.ConvForwardRequest{ID: testID(100 + req).String(), MsgIDs: msgs, Mode: mode, TargetConvIDs: targets})
	}
	details := func(err error) string {
		var fe *Error
		if !errors.As(err, &fe) {
			return ""
		}
		return jsonString(fe.Body.Details)
	}

	for _, tc := range []struct {
		req  protocol.ConvForwardRequest
		want string
	}{
		{protocol.ConvForwardRequest{MsgIDs: ids(1), Mode: "each", TargetConvIDs: []int64{g}}, `{"fields":{"id":"required"}}`},
		{protocol.ConvForwardRequest{ID: testID(9).String(), MsgIDs: ids(1, 1), Mode: "each", TargetConvIDs: []int64{g}}, `{"fields":{"msg_ids":"duplicate"}}`},
		{protocol.ConvForwardRequest{ID: testID(9).String(), MsgIDs: make([]string, 101), Mode: "each", TargetConvIDs: []int64{g}}, `{"fields":{"msg_ids":"too_many"}}`},
		{protocol.ConvForwardRequest{ID: testID(9).String(), MsgIDs: ids(1), Mode: "each", TargetConvIDs: make([]int64, 10)}, `{"fields":{"target_conv_ids":"too_many"}}`},
		{protocol.ConvForwardRequest{ID: testID(9).String(), MsgIDs: ids(1), Mode: "all", TargetConvIDs: []int64{g}}, `{"fields":{"mode":"invalid"}}`},
		{protocol.ConvForwardRequest{ID: testID(9).String(), MsgIDs: ids(1), Mode: "each", TargetConvIDs: []int64{g, g}}, `{"fields":{"target_conv_ids":"duplicate"}}`},
	} {
		if _, err := e.svc.Forward(ctx, 1, g, tc.req); details(err) != tc.want {
			t.Errorf("%+v = %v", tc.req, err)
		}
	}
	// 不在本会话、不在可见范围的是 not_found；已撤回的不能转发，一条都不转。
	e.exec(t, "INSERT INTO conversation_members (conv_id, user_id, role, status, joined_seq, joined_at) VALUES (?, 4, 'member', 'active', 1, ?)", g, t0)
	if _, err = fwd(4, g, 1, "each", ids(1, 2), g); details(err) != `{"msg_ids":["`+testID(1).String()+`"]}` {
		t.Errorf("invisible = %v", err)
	}
	if _, err = fwd(1, g, 1, "merged", ids(2, 3), g); details(err) != `{"msg_ids":["`+testID(3).String()+`"]}` {
		t.Errorf("recalled = %v", err)
	}

	// 逐条转发：按原来的顺序写入，去掉 @ 和引用；各目标互不影响；推给目标会话成员，含转发人。
	e.push.pushes = nil
	r, err := fwd(1, g, 1, "each", ids(2, 1), g, self.ID, other, muted, direct.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Items) != 5 || len(r.Items[0].MsgIDs) != 2 || len(r.Items[1].MsgIDs) != 2 || len(r.Items[4].MsgIDs) != 2 ||
		r.Items[2].Err.Code != protocol.CodeNotFound || r.Items[3].Err.Code != protocol.CodeConvMuted {
		t.Fatalf("each = %s", jsonString(r))
	}
	if p := e.push.pushes; len(p) != 6 || p[0].msg.Seq != 4 || string(p[0].msg.Content) != `{"text":"大家好"}` ||
		string(p[1].msg.Content) != `{"text":"收到"}` || p[0].msg.SenderID != 1 || p[0].except != nil || !equal(p[0].users, []int64{1, 2, 3, 4}) {
		t.Errorf("pushes = %+v", p)
	}
	again, err := fwd(1, g, 1, "each", ids(1, 2), g, self.ID, other, muted, direct.ID) // 重试：消息顺序不同也算同一请求
	if err != nil || jsonString(again) != jsonString(r) || len(e.push.pushes) != 6 {
		t.Errorf("replay = %s %v", jsonString(again), err)
	}
	_, err = fwd(1, g, 1, "each", ids(1, 2), self.ID)
	wantCode(t, err, protocol.CodeConflict)

	// 合并转发：标题按来源会话，条目用原发送者的姓名和发送时间；嵌套的聊天记录只留标题。
	rec := func(target int64, req int, from int64, msgs []string) protocol.ChatRecordContent {
		t.Helper()
		r, err := fwd(1, from, req, "merged", msgs, target)
		if err != nil || r.Items[0].Err != nil {
			t.Fatalf("merged = %s %v", jsonString(r), err)
		}
		p := e.push.pushes[len(e.push.pushes)-1]
		var c protocol.ChatRecordContent
		if p.msg.ID != r.Items[0].MsgIDs[0] || p.msg.Kind != protocol.MsgKindChatRecord || json.Unmarshal(p.msg.Content, &c) != nil {
			t.Fatalf("record push = %+v", p.msg)
		}
		return c
	}
	c := rec(self.ID, 2, g, ids(1, 2))
	if c.Title != "测试群的聊天记录" || len(c.Items) != 2 || c.Items[0].SenderName != "用户2" || string(c.Items[0].Content) != `{"text":"大家好"}` ||
		!c.Items[0].SentAt.Equal(t0) || c.Items[1].SenderName != "用户1" {
		t.Errorf("record = %s", jsonString(c))
	}
	recID := e.push.pushes[len(e.push.pushes)-1].msg.ID
	if c := rec(g, 3, self.ID, []string{recID}); c.Title != "用户1的聊天记录" || string(c.Items[0].Content) != `{"title":"测试群的聊天记录"}` {
		t.Errorf("nested = %s", jsonString(c))
	}
	if c := rec(g, 4, direct.ID, r.Items[4].MsgIDs); c.Title != "用户1和用户2的聊天记录" {
		t.Errorf("direct title = %s", c.Title)
	}
	// 逐条转发聊天记录照原样复制内容。比较解析后的结构：内容存进 MySQL 的 JSON 列后键的顺序会变。
	record := func(raw json.RawMessage) string {
		var c protocol.ChatRecordContent
		if err := json.Unmarshal(raw, &c); err != nil {
			t.Fatal(err)
		}
		return jsonString(c)
	}
	if r, err := fwd(1, self.ID, 5, "each", []string{recID}, direct.ID); err != nil || len(r.Items[0].MsgIDs) != 1 ||
		record(e.push.pushes[len(e.push.pushes)-1].msg.Content) != record(e.push.pushes[6].msg.Content) {
		t.Errorf("each record = %s %v", jsonString(r), err)
	}

	router := gin.New()
	login := func(c *gin.Context) { id, _ := strconv.ParseInt(c.GetHeader("X-User"), 10, 64); c.Set("uid", id) }
	NewHandler(e.svc, login, func(c *gin.Context) int64 { return c.GetInt64("uid") }).Register(router)
	for _, tc := range []struct {
		body string
		code int
	}{
		{`{"id":`, http.StatusBadRequest},
		{`{"id":"` + testID(106).String() + `","msg_ids":["` + testID(2).String() + `"],"mode":"each","target_conv_ids":[` + strconv.FormatInt(g, 10) + `]}`, http.StatusOK},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/v1/convs/"+strconv.FormatInt(g, 10)+"/forward", strings.NewReader(tc.body))
		req.Header.Set("X-User", "1")
		router.ServeHTTP(w, req)
		if w.Code != tc.code {
			t.Errorf("POST forward %s = %d %s", tc.body, w.Code, w.Body.String())
		}
	}
	deny := &denyLimiter{}
	e.svc.limiter = deny
	_, err = fwd(1, g, 7, "each", ids(2), direct.ID)
	wantCode(t, err, protocol.CodeRateLimited)
	if deny.got != "conv.forward 1 20 次 / 1m0s" {
		t.Errorf("转发的限额 = %s", deny.got)
	}
}

// 转发的内容编码后太大时整个请求拒绝，一条都不写、不推；没超过的照常。
func TestForwardTooLarge(t *testing.T) {
	e := newSendEnv(t)
	g := newGroup(t, e.svc.store, 1, 2)
	long := `{"text":"` + strings.Repeat("<", 5000) + `"}` // 编码后每个 6 字节，一条约 30 KB
	var ids []string
	for i := range 40 {
		if _, err := e.send(1, g, i+1, "text", long); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, testID(i+1).String())
	}
	e.push.pushes = nil
	last := int64(40)
	for i, tc := range []struct {
		mode string
		n    int
		ok   bool
	}{{"merged", 8, true}, {"merged", 9, false}, {"each", 34, true}, {"each", 35, false}} {
		r, err := e.svc.Forward(context.Background(), 1, g, protocol.ConvForwardRequest{ID: testID(100 + i).String(), MsgIDs: ids[:tc.n], Mode: tc.mode, TargetConvIDs: []int64{g}})
		var max int64
		if err := e.conn.QueryRow("SELECT MAX(seq) FROM messages WHERE conv_id = ?", g).Scan(&max); err != nil {
			t.Fatal(err)
		}
		if tc.ok {
			if err != nil || r.Items[0].Err != nil || max == last {
				t.Errorf("%s %d 条 = %v，应该能转发", tc.mode, tc.n, err)
			}
			for _, p := range e.push.pushes {
				if b, _ := json.Marshal(p.msg); len(b) > messageBytes+1000 {
					t.Errorf("%s 写进去的一条有 %d 字节", tc.mode, len(b))
				}
			}
			e.push.pushes, last = nil, max
			continue
		}
		var fe *Error
		if !errors.As(err, &fe) || fe.Status != http.StatusBadRequest || jsonString(fe.Body.Details) != `{"fields":{"msg_ids":"too_large"}}` || max != last || len(e.push.pushes) != 0 {
			t.Errorf("%s %d 条 = %v，写了 %d 条，推了 %d 条", tc.mode, tc.n, err, max-last, len(e.push.pushes))
		}
	}
}
