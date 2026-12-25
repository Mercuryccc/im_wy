package im

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

func TestRecall(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	g := newGroup(t, e.svc.store, 1, 2, 3, 4)
	e.exec(t, "UPDATE conversation_members SET role = 'admin' WHERE conv_id = ? AND user_id = 2", g)
	for i, uid := range []int64{3, 4, 3} { // 第 1、2、3 条
		if _, err := e.send(uid, g, i+1, "text", `{"text":"原文"}`); err != nil {
			t.Fatal(err)
		}
	}
	at := func(d time.Duration) { e.svc.now = func() time.Time { return t0.Add(d) } }
	recall := func(uid int64, n int) (*protocol.MsgRecallResponse, error) {
		return e.svc.Recall(ctx, uid, protocol.MsgRecallRequest{ConvID: g, MsgID: testID(n).String()})
	}
	e.push.pushes = nil

	// 发送者本人在 2 分钟内撤回：追加 recall 事件，推给在会话中的全部成员，含撤回人自己的终端。
	at(time.Minute)
	r, err := recall(3, 1)
	if err != nil || r.Recalled.By != 3 || !r.Recalled.At.Equal(t0.Add(time.Minute)) {
		t.Fatalf("recall = %+v %v", r, err)
	}
	if len(e.push.pushes) != 1 {
		t.Fatalf("pushes = %d", len(e.push.pushes))
	}
	p := e.push.pushes[0]
	var sys protocol.SystemContent
	_ = json.Unmarshal(p.msg.Content, &sys)
	if !slices.Equal(p.users, []int64{1, 2, 3, 4}) || p.except != nil || p.msg.Seq != 4 || p.msg.Kind != protocol.MsgKindSystem ||
		sys.Event != protocol.SysEventRecall || sys.ActorID != 3 || sys.MsgID != testID(1).String() || sys.MsgSenderID != 3 ||
		sys.MsgSenderKind != "" {
		t.Errorf("push = %+v %+v", p, sys)
	}
	got, _ := e.svc.SyncMsgs(ctx, 1, protocol.SyncMsgsRequest{ConvID: g, AfterSeq: 0, Limit: 1})
	if m := got.Items[0]; m.Content != nil || m.Recalled == nil || m.Recalled.By != 3 {
		t.Errorf("synced = %+v", m)
	}
	conv, _ := e.svc.Conv(ctx, 1, g)
	if conv.Unread != 2 { // 撤回的和 system 消息不算未读
		t.Errorf("unread = %d", conv.Unread)
	}

	// 再撤回一次返回原来的撤回信息，不再追加事件；超时后也一样。
	at(time.Hour)
	if r, err := recall(3, 1); err != nil || !r.Recalled.At.Equal(t0.Add(time.Minute)) || len(e.push.pushes) != 1 {
		t.Errorf("again = %+v %v", r, err)
	}
	// 超过时限，本人不能撤回；群管理员、群主随时能撤回任何人的。
	at(2*time.Minute + time.Millisecond)
	_, err = recall(3, 3)
	wantCode(t, err, protocol.CodeRecallExpired)
	if ee := (*Error)(nil); !errors.As(err, &ee) || ee.Body.Details["limit_seconds"] != int64(120) || ee.Body.Msg != "已超过 2 分钟，不能撤回" {
		t.Errorf("expired = %+v", ee.Body)
	}
	_, err = recall(4, 3)
	wantCode(t, err, protocol.CodeForbidden)
	if r, err := recall(2, 3); err != nil || r.Recalled.By != 2 {
		t.Errorf("admin recall = %+v %v", r, err)
	}
	if r, err := recall(1, 2); err != nil || r.Recalled.By != 1 {
		t.Errorf("owner recall = %+v %v", r, err)
	}
	last := e.push.pushes[len(e.push.pushes)-1].msg
	_ = json.Unmarshal(last.Content, &sys)
	if sys.ActorID != 1 || sys.MsgSenderID != 4 || last.Seq != 6 {
		t.Errorf("owner event = %+v", sys)
	}

	// system 消息不能撤回；看不到、不存在、别的会话的消息是 not_found。
	sysID := e.push.pushes[0].msg.ID
	_, err = e.svc.Recall(ctx, 1, protocol.MsgRecallRequest{ConvID: g, MsgID: sysID})
	wantCode(t, err, protocol.CodeInvalidRequest)
	for _, req := range []protocol.MsgRecallRequest{{MsgID: testID(1).String()}, {ConvID: g, MsgID: "x"}} {
		_, err = e.svc.Recall(ctx, 1, req)
		wantCode(t, err, protocol.CodeInvalidRequest)
	}
	other := newGroup(t, e.svc.store, 1, 3)
	if _, err := e.send(1, other, 9, "text", `{"text":"别处"}`); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{9, 99} {
		_, err = recall(1, n)
		wantCode(t, err, protocol.CodeNotFound)
	}
	_, err = e.svc.Recall(ctx, 8, protocol.MsgRecallRequest{ConvID: g, MsgID: testID(1).String()})
	wantCode(t, err, protocol.CodeNotFound)
	e.exec(t, "INSERT INTO conversation_members (conv_id, user_id, role, status, joined_seq, joined_at) VALUES (?, 5, 'member', 'active', 6, ?)", g, t0)
	_, err = recall(5, 3) // 入群前的消息
	wantCode(t, err, protocol.CodeNotFound)
	e.exec(t, "UPDATE conversation_members SET status = 'left', left_seq = 6 WHERE conv_id = ? AND user_id = 3", g)
	_, err = recall(3, 3)
	wantCode(t, err, protocol.CodeNotMember)

	// 单聊里不能撤回对方的消息。
	d, _, err := e.svc.Direct(ctx, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.send(2, d.ID, 10, "text", `{"text":"单聊"}`); err != nil {
		t.Fatal(err)
	}
	_, err = e.svc.Recall(ctx, 1, protocol.MsgRecallRequest{ConvID: d.ID, MsgID: testID(10).String()})
	wantCode(t, err, protocol.CodeForbidden)
	at(5 * time.Minute)
	_, err = e.svc.Recall(ctx, 2, protocol.MsgRecallRequest{ConvID: d.ID, MsgID: testID(10).String()})
	wantCode(t, err, protocol.CodeRecallExpired)
	e.set(t, func(v *protocol.AdminMessageSettings) { v.RecallWindow = 300 }) // 后台把时限改成 5 分钟，立即生效
	if _, err := e.svc.Recall(ctx, 2, protocol.MsgRecallRequest{ConvID: d.ID, MsgID: testID(10).String()}); err != nil {
		t.Errorf("direct recall = %v", err)
	}
}

// quotesOf 把消息里的引用写成“序号 被引用的序号 类型 摘要”，过了保留期的后面写“过期”；消息 ID 和发送者也要在。
func quotesOf(t *testing.T, items []protocol.Message) (out []string) {
	t.Helper()
	for _, m := range items {
		var c struct{ Quote *protocol.MsgQuote }
		if _ = json.Unmarshal(m.Content, &c); c.Quote == nil {
			continue
		}
		if c.Quote.SenderID != 1 || c.Quote.MsgID != testID(int(c.Quote.Seq)).String() {
			t.Errorf("引用 = %+v", c.Quote)
		}
		line := fmt.Sprintf("%d %d %s %q", m.Seq, c.Quote.Seq, c.Quote.Kind, c.Quote.Summary)
		if c.Quote.Expired {
			line += " 过期"
		}
		out = append(out, line)
	}
	return out
}

// 消息撤回以后，引用它的消息里不再带它的摘要，从哪里取都一样。
func TestRecalledQuote(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	g := newGroup(t, e.svc.store, 1, 2)
	quote := func(n int) string { return `"quote":{"msg_id":"` + testID(n).String() + `"}}` }
	for i, c := range []string{`{"text":"测试库密码"}`, `{"text":"照常"}`, `{"text":"到期"}`, `{"text":"收到","mentions":[1],` + quote(1), `{"text":"好",` + strings.Replace(quote(2), "}}", `,"expired":true}}`, 1), `{"text":"旧",` + quote(3)} {
		if _, err := e.send(int64(1+i/3), g, i+1, "text", c); err != nil {
			t.Fatal(err)
		}
	}
	e.exec(t, `INSERT INTO messages (conv_id, seq, id, sender_kind, sender_id, kind, content, content_text, hlc, created_at)
		SELECT conv_id, 7, ?, 'user', 2, 'image', JSON_OBJECT('file', JSON_OBJECT('id', 9007199254740993), 'width', 3, 'quote', content->'$.quote'), '', hlc, created_at
		FROM messages WHERE id = ?`, idBytes(7), idBytes(4))
	e.exec(t, "UPDATE conversations SET max_seq = 7 WHERE id = ?", g)
	all := func(want ...string) {
		t.Helper()
		conv, err := e.svc.Conv(ctx, 1, g)
		list, err1 := e.svc.SyncConvs(ctx, 1)
		sync, err2 := e.svc.SyncMsgs(ctx, 1, protocol.SyncMsgsRequest{ConvID: g})
		hist, err3 := e.svc.History(ctx, 1, g, 0, 0)
		byID, err4 := e.svc.MessagesByID(ctx, 1, g, []MsgID{testID(4), testID(5), testID(6), testID(7)})
		if err := errors.Join(err, err1, err2, err3, err4); err != nil {
			t.Fatal(err)
		}
		for name, items := range map[string][]protocol.Message{"补拉": sync.Items, "历史": hist.Items, "按 ID 取": byID.Items} {
			if got := quotesOf(t, items); !slices.Equal(got, want) {
				t.Errorf("%s = %q", name, got)
			}
		}
		if got := quotesOf(t, []protocol.Message{*conv.LastMsg, *list.Items[0].LastMsg}); !slices.Equal(got, []string{want[3], want[3]}) {
			t.Errorf("会话的最后一条 = %q", got)
		}
	}
	// 第 5 条发送时自己填了 expired，不算。
	all(`4 1 text "测试库密码"`, `5 2 text "照常"`, `6 3 text "到期"`, `7 1 text "测试库密码"`)
	if _, err := e.svc.Recall(ctx, 1, protocol.MsgRecallRequest{ConvID: g, MsgID: testID(1).String()}); err != nil {
		t.Fatal(err)
	}
	e.exec(t, "DELETE FROM messages WHERE id = ?", idBytes(3)) // 过了保留期
	e.exec(t, "DELETE FROM messages WHERE seq = 8")            // 撤回事件，让最后一条还是第 7 条
	e.exec(t, "UPDATE conversations SET max_seq = 7 WHERE id = ?", g)
	all(`4 1 text ""`, `5 2 text "照常"`, `6 3 text "" 过期`, `7 1 text ""`)
	got, _ := e.svc.MessagesByID(ctx, 1, g, []MsgID{testID(4), testID(7)})
	var text protocol.TextContent
	var img protocol.ImageContent
	if err := errors.Join(json.Unmarshal(got.Items[0].Content, &text), json.Unmarshal(got.Items[1].Content, &img)); err != nil ||
		text.Text != "收到" || !slices.Equal(text.Mentions, []int64{1}) || img.File.ID != 9007199254740993 || img.Width != 3 {
		t.Errorf("别的字段 = %+v %+v %v", text, img, err)
	}

	// 补全引用以后、写进去以前撤回的：写进去的、推送的都不带。
	late := textMsg(g, 2, testID(9))
	late.Content = json.RawMessage(`{"text":"晚了",` + strings.Replace(quote(1), "}}", `,"seq":1,"sender_id":1,"kind":"text","summary":"测试库密码"}}`, 1))
	m, _, err := e.svc.store.Append(ctx, late, nil, nil)
	if q := quotesOf(t, []protocol.Message{messageView(m)}); err != nil || !slices.Equal(q, []string{`8 1 text ""`}) {
		t.Errorf("刚撤回的 = %q %v", q, err)
	}
	// 用同一个 ID 重发，得到的还是第一次的结果。
	if r, err := e.send(2, g, 4, "text", `{"text":"x"}`); err != nil || !strings.Contains(string(r.Content), "测试库密码") {
		t.Errorf("重发 = %s %v", r.Content, err)
	}
	// 没有引用的不查库。
	c := json.RawMessage(`{"text":"\"quote\""}`)
	if err := hideQuotes(ctx, nil, &c); err != nil {
		t.Error(err)
	}
}
