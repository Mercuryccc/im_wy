package im

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

// newChat 新建一个 AI 对话，写进 n 条回答。
func (e *sendEnv) newChat(t *testing.T, uid int64, n int) int64 {
	t.Helper()
	c, created, err := e.svc.NewAIChat(context.Background(), uid)
	if err != nil || !created || !reflect.DeepEqual(c, &protocol.Conv{ID: c.ID, Type: protocol.ConvTypeApp, PeerAppID: protocol.AppIDAIAssistant,
		MemberCount: 1, CreatedAt: e.svc.now(), Role: protocol.ConvRoleMember, Status: protocol.ConvStatusActive}) {
		t.Fatalf("new = %+v %v %v", c, created, err)
	}
	for range n {
		e.answer(t, c.ID)
	}
	return c.ID
}

func (e *sendEnv) answer(t *testing.T, conv int64) Message {
	t.Helper()
	m := Message{ConvID: conv, ID: NewMsgID(e.svc.now()), SenderKind: protocol.SenderApp, SenderID: protocol.AppIDAIAssistant, Kind: protocol.MsgKindMarkdown,
		Content: []byte(`{"text":"答"}`), ContentText: "答", Origin: protocol.MsgOriginOnline, AI: &protocol.AIMessageMeta{TaskID: "ait_1", Feature: protocol.AIFeatureKB,
			Finish: protocol.AITaskDone, Sources: []protocol.AISource{{No: 1, FileID: 5, FileName: "制度.docx", Snippet: "摘录"}}}}
	m, _, err := e.svc.store.Append(context.Background(), m, nil, e.svc.stamp)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// newChatEnv 有用户 1、2。
func newChatEnv(t *testing.T) *sendEnv {
	e := newSendEnv(t)
	for id := 1; id <= 2; id++ {
		e.exec(t, "INSERT INTO users (id, username, display_name, password_hash, status, source, created_at, updated_at) VALUES (?, ?, 'a', 'x', 'active', 'manual', NOW(), NOW())",
			id, "T"+strconv.Itoa(id))
	}
	return e
}

func TestAIChats(t *testing.T) {
	e := newChatEnv(t)
	ctx := context.Background()
	list := func(q protocol.AIChatListQuery) ([]int64, string) {
		t.Helper()
		r, err := e.svc.AIChats(ctx, 1, q)
		if err != nil || r.Items == nil {
			t.Fatal(r, err)
		}
		ids := []int64{}
		for _, c := range r.Items {
			ids = append(ids, c.ID)
		}
		return ids, r.NextCursor
	}

	a := e.newChat(t, 1, 0)
	if got, _ := list(protocol.AIChatListQuery{}); len(got) != 0 {
		t.Errorf("空对话不在列表里：%v", got)
	}
	if again, created, err := e.svc.NewAIChat(ctx, 1); err != nil || created || again.ID != a { // 已有空对话时返回它
		t.Fatalf("again = %+v %v %v", again, created, err)
	}
	e.newChat(t, 2, 1) // 别人的
	e.answer(t, a)
	b := e.newChat(t, 1, 1) // 和 a 同一时间
	e.svc.now = func() time.Time { return t0.Add(time.Minute) }
	c := e.newChat(t, 1, 2)
	if _, _, err := e.svc.SelfConv(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := NewAppSender(e.svc.store, e.svc.now).Send(ctx, card(t, testID(1), 1, "公告")); err != nil { // 其他应用的会话
		t.Fatal(err)
	}
	if got, next := list(protocol.AIChatListQuery{}); !slices.Equal(got, []int64{c, b, a}) || next != "" {
		t.Errorf("list = %v %q", got, next)
	}
	page1, next := list(protocol.AIChatListQuery{Limit: 2})
	page2, end := list(protocol.AIChatListQuery{Limit: 2, Cursor: next})
	if !slices.Equal(page1, []int64{c, b}) || !slices.Equal(page2, []int64{a}) || end != "" {
		t.Errorf("pages = %v %v %q", page1, page2, end)
	}
	for _, q := range []protocol.AIChatListQuery{{Limit: 201}, {Limit: -1}, {Cursor: "x"}, {Cursor: "5"}} {
		_, err := e.svc.AIChats(ctx, 1, q)
		wantCode(t, err, protocol.CodeInvalidRequest)
	}

	// 消息带 ai；撤回后不带，出处里有文件的摘录。
	m := e.answer(t, a)
	last := func() protocol.Message {
		v, err := e.svc.Conv(ctx, 1, a)
		if err != nil || v.LastMsg == nil {
			t.Fatal(v, err)
		}
		return *v.LastMsg
	}
	if got := last(); !reflect.DeepEqual(got.AI, m.AI) {
		t.Errorf("ai = %+v", got.AI)
	}
	e.exec(t, "UPDATE messages SET recalled_at = created_at, recalled_by = 1, recalled_by_kind = 'app' WHERE conv_id = ? AND seq = ?", a, m.Seq)
	if got := last(); got.AI != nil || got.Content != nil || got.Recalled == nil {
		t.Errorf("recalled = %+v", got)
	}

	// 删除：不在两个列表里，消息还在；再删不再推送；又有新消息后重新出现。
	e.push.pushes = nil
	for range 2 {
		if err := e.svc.DeleteAIChat(ctx, 1, a); err != nil {
			t.Fatal(err)
		}
	}
	if p := e.push.pushes; len(p) != 1 || !slices.Equal(p[0].users, []int64{1}) ||
		p[0].d != (protocol.ConvSettingsEvent{Kind: protocol.EventConvSettings, ConvID: a, HiddenSeq: 2}) {
		t.Errorf("delete push = %+v", p)
	}
	if got, _ := list(protocol.AIChatListQuery{}); !slices.Equal(got, []int64{c, b}) || slices.Contains(listed(t, e, 1), a) {
		t.Errorf("after delete = %v", got)
	}
	if h, err := e.svc.History(ctx, 1, a, 0, 0); err != nil || len(h.Items) != 2 {
		t.Errorf("history = %+v %v", h, err)
	}
	e.answer(t, a)
	if got, _ := list(protocol.AIChatListQuery{}); !slices.Equal(got, []int64{c, a, b}) {
		t.Errorf("after new message = %v", got)
	}
}

func TestAIChatTitle(t *testing.T) {
	e := newChatEnv(t)
	ctx := context.Background()
	id := e.newChat(t, 1, 0)
	e.push.pushes = nil
	v, err := e.svc.RenameAIChat(ctx, 1, id, "  "+strings.Repeat("差", 30)+" ")
	if err != nil || v.Title != strings.Repeat("差", 30) {
		t.Fatalf("rename = %+v %v", v, err)
	}
	if p := e.push.pushes; len(p) != 1 || !slices.Equal(p[0].users, []int64{1}) || p[0].except != nil || p[0].t != protocol.FrameEventPush ||
		p[0].d != (protocol.AIChatUpdatedEvent{Kind: protocol.EventAIChatUpdated, ConvID: id, Title: v.Title}) {
		t.Errorf("push = %+v", p)
	}
	for _, title := range []string{" ", strings.Repeat("差", 31)} {
		_, err := e.svc.RenameAIChat(ctx, 1, id, title)
		wantCode(t, err, protocol.CodeInvalidRequest)
	}
	// 还没有消息的删除后标题去掉，下次新建又用它。
	if err := e.svc.DeleteAIChat(ctx, 1, id); err != nil {
		t.Fatal(err)
	}
	if v, created, err := e.svc.NewAIChat(ctx, 1); err != nil || created || v.ID != id || v.Title != "" {
		t.Errorf("reuse = %+v %v %v", v, created, err)
	}
	// 别人的、不是 AI 对话的都当作不存在。
	g := newGroup(t, e.svc.store, 1, 2)
	for _, x := range []struct{ uid, conv int64 }{{2, id}, {1, g}, {1, 999}} {
		_, err := e.svc.RenameAIChat(ctx, x.uid, x.conv, "新标题")
		wantCode(t, err, protocol.CodeNotFound)
		wantCode(t, e.svc.DeleteAIChat(ctx, x.uid, x.conv), protocol.CodeNotFound)
	}
}

// 同时点几次“新对话”只建一个；太频繁时拒绝，已有空对话的不算。
func TestNewAIChatOnce(t *testing.T) {
	e := newChatEnv(t)
	ids := make([]int64, 8)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Go(func() {
			c, _, err := e.svc.NewAIChat(context.Background(), 1)
			if err != nil {
				t.Error(err)
				return
			}
			ids[i] = c.ID
		})
	}
	wg.Wait()
	slices.Sort(ids)
	if len(slices.Compact(ids)) != 1 {
		t.Errorf("ids = %v", ids)
	}
	lim := &denyLimiter{}
	e.svc.limiter = lim
	if _, _, err := e.svc.NewAIChat(context.Background(), 1); err != nil {
		t.Error(err)
	}
	_, _, err := e.svc.NewAIChat(context.Background(), 2)
	wantCode(t, err, protocol.CodeRateLimited)
	if lim.got != "ai.chat 2 20 次 / 1m0s" {
		t.Errorf("limit = %q", lim.got)
	}
}

func TestAIChatHTTP(t *testing.T) {
	e := newChatEnv(t)
	router := gin.New()
	login := func(c *gin.Context) { id, _ := strconv.ParseInt(c.GetHeader("X-User"), 10, 64); c.Set("uid", id) }
	NewHandler(e.svc, login, func(c *gin.Context) int64 { return c.GetInt64("uid") }).Register(router)
	for _, tc := range []struct {
		method, path, body string
		code               int
		want               string
	}{
		{"POST", "", "", http.StatusCreated, `"peer_app_id":1`},
		{"POST", "", "", http.StatusOK, `"id":1`},
		{"PATCH", "/1", `{"title":"报销"}`, http.StatusOK, `"title":"报销"`},
		{"PATCH", "/1", `{}`, http.StatusBadRequest, `"title":"required"`},
		{"PATCH", "/x", `{"title":"报销"}`, http.StatusNotFound, protocol.CodeNotFound},
		{"GET", "", "", http.StatusOK, `{"items":[]}`},
		{"GET", "?limit=x", "", http.StatusBadRequest, `"limit":"invalid"`},
		{"DELETE", "/1", "", http.StatusNoContent, ""},
		{"DELETE", "/2", "", http.StatusNotFound, "AI 对话不存在"},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(tc.method, "/api/v1/ai/chats"+tc.path, strings.NewReader(tc.body))
		r.Header.Set("X-User", "1")
		router.ServeHTTP(w, r)
		if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("%s %s = %d %s", tc.method, tc.path, w.Code, w.Body)
		}
	}
}
