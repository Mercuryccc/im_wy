package im

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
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
