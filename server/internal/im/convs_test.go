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
	"time"

	"github.com/gin-gonic/gin"

	"im/server/internal/protocol"
)

func TestSyncConvsAndDetail(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	now := t0
	e.svc.now = func() time.Time { now = now.Add(time.Second); return now }
	st := e.svc.store
	n := 0
	say := func(uid, conv int64, body string) {
		t.Helper()
		n++
		if _, err := e.send(uid, conv, n, "text", body); err != nil {
			t.Fatal(err)
		}
	}
	a := newGroup(t, st, 1, 2, 3)
	say(2, a, `{"text":"一"}`)
	say(2, a, `{"text":"二","mentions":[1]}`)
	say(1, a, `{"text":"三"}`)
	say(2, a, `{"text":"四"}`)
	two := []Member{{UserID: 1, Role: protocol.ConvRoleMember, JoinedAt: t0}, {UserID: 2, Role: protocol.ConvRoleMember, JoinedAt: t0}}
	direct, err := st.CreateConv(ctx, Conv{Type: protocol.ConvTypeDirect, DirectKey: "1:2", CreatedAt: t0}, two)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateConv(ctx, Conv{Type: protocol.ConvTypeSelf, DirectKey: "1:1", CreatedAt: t0}, two[:1]); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateConv(ctx, Conv{Type: protocol.ConvTypeDirect, DirectKey: "1:3", CreatedAt: t0},
		[]Member{two[0], {UserID: 3, Role: protocol.ConvRoleMember, JoinedAt: t0}}); err != nil {
		t.Fatal(err)
	}
	say(2, direct, `{"text":"在吗"}`)
	b := newGroup(t, st, 3, 1)
	c := newGroup(t, st, 2, 1)
	for range 4 {
		say(2, c, `{"text":"C 群"}`)
	}
	e.exec(t, "UPDATE conversation_members SET pinned = TRUE WHERE conv_id = ? AND user_id = 1", b)
	e.exec(t, "UPDATE conversations SET mute_all = TRUE WHERE id = ?", b)
	e.exec(t, "UPDATE conversation_members SET status = 'removed', joined_seq = 1, left_seq = 3 WHERE conv_id = ? AND user_id = 1", c)

	r, err := e.svc.SyncConvs(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	var got []int64
	for _, v := range r.Items {
		got = append(got, v.ID)
	}
	// 置顶的 b 在前，然后按最后一条消息时间倒序；没有消息的单聊和文件传输助手不出现。
	if want := []int64{b, c, direct, a}; !equal(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	vb, vc, vd, va := r.Items[0], r.Items[1], r.Items[2], r.Items[3]
	if va.Unread != 3 || va.MentionSeq != 2 || va.MaxSeq != 4 || va.LastMsg == nil || va.LastMsg.Seq != 4 ||
		va.MemberCount != 3 || va.Role != protocol.ConvRoleOwner || va.Name != "测试群" || va.ReadonlyReason != "" {
		t.Errorf("a = %+v", va)
	}
	if vb.ReadonlyReason != protocol.ConvReadonlyMuted || !vb.Pinned || vb.MaxSeq != 0 || vb.LastMsg != nil {
		t.Errorf("b = %+v", vb)
	}
	if vc.Status != protocol.ConvStatusRemoved || vc.ReadonlyReason != protocol.ConvReadonlyRemoved || vc.MaxSeq != 3 ||
		vc.LeftSeq != 3 || vc.LastMsg.Seq != 3 || vc.Unread != 2 {
		t.Errorf("c = %+v", vc)
	}
	if vd.PeerUser == nil || vd.PeerUser.ID != 2 || vd.PeerUser.DisplayName != "用户2" || vd.MemberCount != 2 || vd.Name != "" {
		t.Errorf("direct = %+v", vd)
	}

	e.exec(t, "UPDATE conversation_members SET hidden_seq = 1 WHERE conv_id = ? AND user_id = 1", direct)
	if r, _ := e.svc.SyncConvs(ctx, 1); len(r.Items) != 3 {
		t.Errorf("从列表移除后没有新消息的单聊不出现：%d 个", len(r.Items))
	}

	// GET /api/v1/convs/{conv_id}：从列表移除、被移出的也能取；从没加入过、不存在的回 404。
	gin.SetMode(gin.TestMode)
	router := gin.New()
	login := func(c *gin.Context) { id, _ := strconv.ParseInt(c.GetHeader("X-User"), 10, 64); c.Set("uid", id) }
	NewHandler(e.svc, login, func(c *gin.Context) int64 { return c.GetInt64("uid") }).Register(router)
	for _, tc := range []struct {
		user, path string
		code       int
	}{
		{"1", "/api/v1/convs/" + strconv.FormatInt(direct, 10), http.StatusOK},
		{"1", "/api/v1/convs/" + strconv.FormatInt(c, 10), http.StatusOK},
		{"9", "/api/v1/convs/" + strconv.FormatInt(a, 10), http.StatusNotFound},
		{"1", "/api/v1/convs/999999", http.StatusNotFound},
		{"1", "/api/v1/convs/abc", http.StatusNotFound},
	} {
		req := httptest.NewRequest("GET", tc.path, nil)
		req.Header.Set("X-User", tc.user)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != tc.code {
			t.Errorf("%s %s = %d %s", tc.user, tc.path, w.Code, w.Body.String())
			continue
		}
		if tc.code == http.StatusOK {
			var v protocol.Conv
			_ = json.Unmarshal(w.Body.Bytes(), &v)
			if v.ID == direct && v.HiddenSeq != 1 || v.ID == c && v.Status != protocol.ConvStatusRemoved {
				t.Errorf("%s = %s", tc.path, w.Body.String())
			}
		}
	}
}

func equal(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// @本人的消息过了保留期被删掉、又没有别的未读时，不再说有人 @；撤回的还在库里，不受影响。
func TestMentionExpired(t *testing.T) {
	e := newSendEnv(t)
	g := newGroup(t, e.svc.store, 1, 2)
	for n, text := range []string{`{"text":"一"}`, `{"text":"二","mentions":[1]}`, `{"text":"三"}`} {
		if _, err := e.send(2, g, n+1, "text", text); err != nil {
			t.Fatal(err)
		}
	}
	mention := func(name string, unread, want int64) {
		t.Helper()
		r, err := e.svc.SyncConvs(context.Background(), 1)
		if err != nil || len(r.Items) != 1 || r.Items[0].Unread != unread || r.Items[0].MentionSeq != want {
			t.Errorf("%s：%+v %v", name, r, err)
		}
	}
	mention("都在", 3, 2)
	e.exec(t, "DELETE FROM messages WHERE seq < 3")
	mention("后面还有没读的，读过就消掉", 1, 2)
	e.exec(t, "DELETE FROM messages")
	mention("都删掉了", 0, 0)
	e.exec(t, "UPDATE conversation_members SET mention_seq = 4 WHERE user_id = 1")
	if _, err := e.send(2, g, 4, "text", `{"text":"四","mentions":[1]}`); err != nil {
		t.Fatal(err)
	}
	e.exec(t, "UPDATE messages SET recalled_at = created_at")
	mention("撤回的", 0, 4)
}

// 会话列表里最后一条消息只带摘要：很多会话的最后一条都是很长的内容时，响应也不大。
func TestLastMsgIsBrief(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	long := strings.Repeat("长", 5000)
	item := protocol.ChatRecordItem{SenderKind: "user", SenderName: "用户1", Kind: "text", Content: json.RawMessage(`{"text":"` + long + `"}`), SentAt: t0}
	record := jsonString(protocol.ChatRecordContent{Title: "测试群的聊天记录", Items: slices.Repeat([]protocol.ChatRecordItem{item}, 16)})
	quote := `"quote":{"msg_id":"` + testID(1).String() + `","text":"` + strings.Repeat("引", 100) + `"}`
	file := `{"id":7,"name":"a.png","size":3}`
	for _, c := range []struct{ kind, content, want string }{
		{"chat_record", record, `{"title":"测试群的聊天记录"}`},
		{"text", `{"text":"` + long + `","mentions":[1],` + quote + `}`, `{"text":"` + long[:600] + `"}`},
		{"markdown", `{"title":"周报","text":"` + long + `"}`, `{"title":"周报","text":"` + long[:600] + `"}`},
		{"link", `{"title":"通知","desc":"说明","url":"https://a.example/"}`, `{"title":"通知"}`},
		{"card", `{"title":"告警","fields":[{"label":"主机","value":"a"}]}`, `{"title":"告警"}`},
		{"image", `{"file":` + file + `,"width":1,"height":2,` + quote + `}`, `{"file":` + file + `,"width":1,"height":2}`},
		{"system", `{"event":"group_dissolved"}`, `{"event":"group_dissolved"}`},
		{"system", `{"event":"group_notice","actor_id":1,"text":"` + strings.Repeat("<", 1000) + `"}`, `{"event":"group_notice","actor_id":1}`},
	} {
		g := newGroup(t, e.svc.store, 1, 2)
		e.exec(t, `INSERT INTO messages (conv_id, seq, id, sender_kind, sender_id, kind, content, content_text, hlc, created_at, origin)
			VALUES (?, 1, UUID_TO_BIN(UUID()), 'user', 2, ?, ?, ?, 1, ?, 'online')`, g, c.kind, c.content, long, t0)
		e.exec(t, "UPDATE conversations SET max_seq = 1 WHERE id = ?", g)
		norm := func(raw []byte) string { // JSON 列里键的顺序会变
			var v any
			_ = json.Unmarshal(raw, &v)
			return jsonString(v)
		}
		one, err := e.svc.Conv(ctx, 1, g)
		if err != nil || one.LastMsg == nil || norm(one.LastMsg.Content) != norm([]byte(c.want)) {
			t.Errorf("%s = %.300s %v", c.kind, jsonString(one), err)
		}
	}
	brief := protocol.LastMsgOf(protocol.Message{Kind: protocol.MsgKindMarkdown, Content: json.RawMessage(`{"text":"` + long + `"}`), AI: &protocol.AIMessageMeta{
		Feature: protocol.AIFeatureKB, KB: &protocol.AIKBMeta{SpaceCount: 4}, Sources: []protocol.AISource{{No: 1}, {No: 2}, {No: 3}}, Sensitive: true}})
	if brief.AI.KB == nil || brief.AI.KB.SpaceCount != 4 || len(brief.AI.Sources) != 1 || brief.AI.Sources[0].No != 1 || !brief.AI.Sensitive {
		t.Errorf("知识库的回答 = %s", jsonString(brief.AI))
	}
	for range 200 {
		g := newGroup(t, e.svc.store, 1, 2)
		e.exec(t, `INSERT INTO messages (conv_id, seq, id, sender_kind, sender_id, kind, content, content_text, hlc, created_at, origin)
			VALUES (?, 1, UUID_TO_BIN(UUID()), 'user', 2, 'chat_record', ?, '', 1, ?, 'online')`, g, record, t0)
		e.exec(t, "UPDATE conversations SET max_seq = 1 WHERE id = ?", g)
	}
	r, err := e.svc.SyncConvs(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(jsonString(r)); len(r.Items) != 208 || n > pageBytes {
		t.Errorf("%d 个会话，%d 字节", len(r.Items), n)
	}
}
