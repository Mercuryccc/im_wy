package im

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

	"im/server/internal/gateway"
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
		{"GET", "?limit=0", "", http.StatusBadRequest, `"limit":"invalid"`},
		{"GET", "?limit=200", "", http.StatusOK, `{"items":[]}`},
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

// fakeAssistant 是假的 AI：记下每次调用，如“问 1 m:问题”“答 1:问题”“让出”“停 1 5”。
type fakeAssistant struct {
	err  error
	hook func()
	list []string
}

func (a *fakeAssistant) add(format string, v ...any) {
	a.list = append(a.list, fmt.Sprintf(format, v...))
}

func (a *fakeAssistant) Ask(_ context.Context, uid int64, modelID, text string) (func(*Message), error) {
	if a.err != nil {
		return nil, a.err
	}
	a.add("问 %d %s:%s", uid, modelID, text)
	if a.hook != nil {
		a.hook()
	}
	return func(q *Message) {
		if q == nil {
			a.add("让出")
			return
		}
		a.add("答 %d:%s", q.Seq, q.ContentText)
	}, nil
}

func (a *fakeAssistant) AskInGroup(q *Message, asker Member) {
	a.add("群 %d %d:%s", asker.UserID, q.Seq, q.ContentText)
}

func (a *fakeAssistant) StopChat(_ context.Context, uid, conv int64) { a.add("停 %d %d", uid, conv) }

func (a *fakeAssistant) QuestionRecalled(id MsgID) { a.add("撤回 %x", id[15:]) }

func (a *fakeAssistant) Summary(_ context.Context, uid int64, id string) (string, *protocol.AIMessageMeta, error) {
	a.add("总结 %d %s", uid, id)
	return "今天的总结", &protocol.AIMessageMeta{TaskID: id, Feature: protocol.AIFeatureSummary, Finish: protocol.AITaskDone}, a.err
}

func (a *fakeAssistant) take() string {
	s := strings.Join(a.list, "，")
	a.list = nil
	return s
}

func TestAskInChat(t *testing.T) {
	e := newChatEnv(t)
	ctx := context.Background()
	id := e.newChat(t, 1, 0)
	_, err := e.send(1, id, 1, "text", `{"text":"没有接上 AI"}`)
	wantCode(t, err, protocol.CodeForbidden)

	ai := &fakeAssistant{}
	e.svc.ai = ai
	title := func() string {
		t.Helper()
		v, err := e.svc.Conv(ctx, 1, id)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%s/%d", v.Title, v.MaxSeq)
	}
	// 不能问的不写入，也不取标题；内容不对的不占名额。
	ai.err = fail(http.StatusServiceUnavailable, protocol.CodeAIQueueFull, "", nil)
	_, err = e.send(1, id, 1, "text", `{"text":"问题"}`)
	wantCode(t, err, protocol.CodeAIQueueFull)
	ai.err = nil
	for _, c := range [][2]string{{"image", `{"file_id":1}`}, {"text", `{"text":""}`}, {"text", `{"text":" \n\t"}`}} {
		_, err = e.send(1, id, 1, c[0], c[1])
		wantCode(t, err, protocol.CodeInvalidRequest)
	}
	_, err = e.send(2, id, 1, "text", `{"text":"别人的对话"}`)
	wantCode(t, err, protocol.CodeNotFound)
	if got := ai.take() + title(); got != "/0" {
		t.Errorf("没有写入 = %q", got)
	}

	// 第一个提问写入后取前 20 个字作标题；重发不再问。
	e.push.pushes = nil
	long := strings.Repeat("差旅", 11)
	for range 2 {
		r, err := e.svc.Send(ctx, gateway.Identity{UserID: 1, DeviceID: "dv_1"}, protocol.MsgSendRequest{ID: testID(1).String(), ConvID: id, Kind: "text", ModelID: "1:big",
			Content: json.RawMessage(`{"text":" 住宿费\n` + long + `"}`)}, nil)
		if err != nil || r.Seq != 1 {
			t.Fatal(r, err)
		}
	}
	want := "住宿费 " + strings.Repeat("差旅", 8)
	if got := ai.take(); !strings.HasPrefix(got, "问 1 1:big: 住宿费\n"+long+"，答 1:") || strings.Count(got, "，") != 1 || title() != want+"/1" {
		t.Errorf("提问 = %q %q", got, title())
	}
	if p := e.push.pushes; len(p) != 2 || p[0].t != protocol.FrameMsgPush || p[1].d != (protocol.AIChatUpdatedEvent{Kind: protocol.EventAIChatUpdated, ConvID: id, Title: want}) {
		t.Errorf("push = %+v", p)
	}
	if _, err := e.send(1, id, 2, "text", `{"text":"第二个"}`); err != nil || title() != want+"/2" {
		t.Errorf("第二个提问 = %v %q", err, title())
	}
	ai.take()
	// 重命名过的不改。
	other := e.newChat(t, 1, 0)
	if _, err := e.svc.RenameAIChat(ctx, 1, other, "周报"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.send(1, other, 3, "text", `{"text":"问题"}`); err != nil {
		t.Fatal(err)
	}
	if v, err := e.svc.Conv(ctx, 1, other); err != nil || v.Title != "周报" {
		t.Errorf("重命名过的 = %+v %v", v, err)
	}
	ai.take()
	// 同时重发，另一个先写成了：让出名额，不答两遍。
	ai.hook = func() {
		if _, _, err := e.svc.store.Append(ctx, Message{ConvID: other, ID: testID(4), SenderKind: protocol.SenderUser, SenderID: 1, Kind: protocol.MsgKindText,
			Content: []byte(`{"text":"问题"}`), Origin: protocol.MsgOriginOnline}, nil, e.svc.stamp); err != nil {
			t.Error(err)
		}
	}
	if r, err := e.send(1, other, 4, "text", `{"text":"问题"}`); err != nil || r.Seq != 2 || ai.take() != "问 1 :问题，让出" {
		t.Errorf("同时重发 = %+v %v", r, err)
	}

	// 知识库问答由 AI 模块带着自己的检查写提问：重发不再问，别人的对话、群都不行。
	ask := func(uid, conv int64, n int) string {
		q, again, err := e.svc.AskChat(ctx, gateway.Identity{UserID: uid, DeviceID: "dv_1"}, conv, testID(n), "查文件", func(ctx context.Context) (func(*Message), error) { return ai.Ask(ctx, uid, "库", "") })
		return fmt.Sprintf("%d %s %t %v %s", q.Seq, q.ContentText, again, err, ai.take())
	}
	ai.hook = nil
	for want, got := range map[string]string{"3 查文件 false <nil> 问 1 库:，答 3:查文件": ask(1, other, 5), "0  false im: not found ": ask(2, other, 6), "0  false im: conflict ": ask(1, id, 4)} {
		if got != want {
			t.Errorf("知识库问答 = %q，应为 %q", got, want)
		}
	}
	if got := ask(1, other, 5); got != "3 查文件 true <nil> " {
		t.Errorf("重发 = %q", got)
	}

	// 删除时先停下没结束的回答。
	if err := e.svc.DeleteAIChat(ctx, 1, id); err != nil || ai.take() != fmt.Sprintf("停 1 %d", id) {
		t.Errorf("删除 = %v", err)
	}
}

func TestAskInGroup(t *testing.T) {
	e := newChatEnv(t)
	ai := &fakeAssistant{}
	e.svc.ai = ai
	conv := newGroup(t, e.svc.store, 1, 2)
	files, err := e.svc.store.CreateConv(context.Background(), Conv{Type: protocol.ConvTypeSelf, DirectKey: "self:1", CreatedAt: t0}, []Member{{UserID: 1, Role: protocol.ConvRoleMember, JoinedAt: t0}})
	if err != nil {
		t.Fatal(err)
	}
	send := func(id int64, n int, apps string) error {
		_, err := e.send(1, id, n, "text", `{"text":"@AI 助手 哪天？","mention_apps":`+apps+`}`)
		return err
	}
	for _, c := range []struct {
		conv       int64
		apps, want string
	}{{conv, "[2]", "not_found"}, {conv, "[1,2]", "not_found"}, {files, "[1]", "not_group"}, {e.newChat(t, 1, 0), "[1]", "not_group"}} {
		var ae *Error
		if err := send(c.conv, 1, c.apps); !errors.As(err, &ae) || !strings.Contains(jsonString(ae.Body.Details), `"content.mention_apps":"`+c.want+`"`) {
			t.Errorf("%s = %v", c.apps, err)
		}
	}
	for range 2 { // 重发不再问
		if err := send(conv, 1, "[1,1]"); err != nil {
			t.Fatal(err)
		}
	}
	if err := send(conv, 2, "[]"); err != nil {
		t.Fatal(err)
	}
	if got := ai.take(); got != "群 1 1:@AI 助手 哪天？" {
		t.Errorf("群里 @AI 助手 = %q", got)
	}
	m, err := e.svc.store.Message(context.Background(), conv, 1)
	if err != nil || !strings.Contains(strings.ReplaceAll(string(m.Content), " ", ""), `"mention_apps":[1]`) {
		t.Errorf("写入 = %s %v", m.Content, err)
	}
	for range 2 { // 撤回过的不再通知
		if _, err := e.svc.Recall(context.Background(), 1, protocol.MsgRecallRequest{ConvID: conv, MsgID: m.ID.String()}); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := ai.take(), fmt.Sprintf("撤回 %x", m.ID[15:]); got != want {
		t.Errorf("撤回提问 = %q，应该是 %q", got, want)
	}
}
