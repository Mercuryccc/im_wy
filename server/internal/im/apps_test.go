package im

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"im/server/internal/db"
	"im/server/internal/protocol"
)

func card(t *testing.T, id MsgID, user int64, title string) AppMessage {
	t.Helper()
	m, err := AppMessage{ID: id, AppID: protocol.AppIDNoticeAssistant, UserID: user}.Card(protocol.CardContent{Title: title,
		Buttons: []protocol.CardButton{{Text: "查看全文", URL: "https://im.example.local/notices/88"}}})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func (e *sendEnv) pending(t *testing.T) int {
	t.Helper()
	n, err := e.svc.pushPending(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestAppSend(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	var indexed []string
	e.svc.store.OnChange = func(_ context.Context, _ *db.Queries, m Message) error {
		indexed = append(indexed, m.ContentText)
		return nil
	}
	app := NewAppSender(e.svc.store, func() time.Time { return t0 })
	first, err := app.Send(ctx, card(t, testID(1), 7, "停电通知"))
	if err != nil || first.Seq != 1 || first.CreatedAt != t0 {
		t.Fatalf("第一条 = %+v %v", first, err)
	}
	if again, err := app.Send(ctx, card(t, testID(1), 7, "改了也不算")); err != nil || again.Seq != 1 || again.ConvID != first.ConvID || again.ContentText != "停电通知" {
		t.Errorf("重试 = %+v %v", again, err)
	}
	second, err := app.Send(ctx, card(t, testID(2), 7, "第二条"))
	if err != nil || second.ConvID != first.ConvID || second.Seq != 2 || second.HLC <= first.HLC {
		t.Errorf("第二条 = %+v %v", second, err)
	}
	if !slices.Equal(indexed, []string{"停电通知", "第二条"}) {
		t.Errorf("建索引 = %v", indexed)
	}
	bad := card(t, testID(3), 8, "写一半")
	bad.With = func(context.Context, *db.Queries, Message) error { return errors.New("公告已撤回") }
	if _, err := app.Send(ctx, bad); err == nil {
		t.Error("With 出错时不该发出去")
	}
	if _, err := e.svc.store.DirectConv(ctx, appKey(2, 8)); !errors.Is(err, ErrNotFound) {
		t.Errorf("没发成却留下了会话：%v", err)
	}

	// 会话列表里是一个不能回复的应用会话。
	list, err := e.svc.SyncConvs(ctx, 7)
	if err != nil || len(list.Items) != 1 {
		t.Fatalf("会话列表 = %+v %v", list, err)
	}
	if c := list.Items[0]; c.Type != protocol.ConvTypeApp || c.PeerAppID != 2 || c.ReadonlyReason != protocol.ConvReadonlyAppNotice || c.Unread != 2 ||
		c.LastMsg == nil || c.LastMsg.SenderKind != protocol.SenderApp || c.LastMsg.SenderID != 2 || c.LastMsg.Kind != protocol.MsgKindCard {
		t.Errorf("应用会话 = %+v", c)
	}
	_, err = e.send(7, first.ConvID, 9, "text", `{"text":"收到"}`)
	wantCode(t, err, protocol.CodeForbidden)

	// 推送：每条一次，推完就没有了；消息已被清理的跳过。
	e.exec(t, "INSERT INTO message_pushes (conv_id, seq) VALUES (?, 99)", first.ConvID)
	if n := e.pending(t); n != 3 || len(e.push.pushes) != 2 {
		t.Fatalf("处理了 %d 条，推送 %+v", n, e.push.pushes)
	}
	if p := e.push.pushes[1]; !slices.Equal(p.users, []int64{7}) || p.t != protocol.FrameMsgPush || p.msg.Seq != 2 || p.msg.ID != testID(2).String() {
		t.Errorf("推送 = %+v", p)
	}
	if n := e.pending(t); n != 0 {
		t.Errorf("又推了 %d 条", n)
	}
}

// 同时给同一个人发的几条，会话只建一个，一条不少。
func TestAppSendTogether(t *testing.T) {
	e := newSendEnv(t)
	app := NewAppSender(e.svc.store, nil)
	var wg sync.WaitGroup
	for i := range 8 {
		m := card(t, testID(i+1), 7, "告警")
		wg.Go(func() {
			if _, err := app.Send(context.Background(), m); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	list, err := e.svc.SyncConvs(context.Background(), 7)
	if err != nil || len(list.Items) != 1 || list.Items[0].MaxSeq != 8 {
		t.Errorf("会话 = %+v %v", list, err)
	}
}

func TestAppRecall(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	now := t0
	app := NewAppSender(e.svc.store, func() time.Time { return now })
	m, err := app.Send(ctx, card(t, testID(1), 7, "停电通知"))
	if err != nil {
		t.Fatal(err)
	}
	e.pending(t)
	now = t0.Add(48 * time.Hour) // 不受撤回时限限制
	for id, app2 := range map[MsgID]int64{testID(1): protocol.AppIDSystemNotice, testID(9): protocol.AppIDNoticeAssistant} {
		if err := app.Recall(ctx, app2, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("撤回别的应用的、没有的消息 = %v", err)
		}
	}
	for range 2 { // 重试不再追加撤回事件
		if err := app.Recall(ctx, protocol.AppIDNoticeAssistant, testID(1)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := e.svc.store.Message(ctx, m.ConvID, m.Seq)
	if v := messageView(got); err != nil || v.Content != nil || v.Recalled == nil || v.Recalled.ByKind != protocol.SenderApp || v.Recalled.By != 2 || !v.Recalled.At.Equal(now) {
		t.Errorf("撤回后 = %+v %v", got, err)
	}
	if n := e.pending(t); n != 1 {
		t.Fatalf("推送了 %d 条", n)
	}
	p := e.push.pushes[1].msg
	var ev protocol.SystemContent
	if err := json.Unmarshal(p.Content, &ev); err != nil || p.Seq != 2 || p.SenderKind != protocol.SenderSystem ||
		!reflect.DeepEqual(ev, protocol.SystemContent{Event: protocol.SysEventRecall, ActorID: 2, ActorKind: "app", MsgID: testID(1).String(),
			MsgSenderID: 2, MsgSenderKind: "app"}) {
		t.Errorf("撤回事件 = %+v %s %v", p, p.Content, err)
	}
}

type appNames map[int64]string

func (a appNames) Names(context.Context, []int64) (map[int64]string, error) { return a, nil }

// 应用会话里的卡片只能合并转发，标题和条目用应用的名称；转发出去的聊天记录能再逐条转发。
func TestForwardAppMessages(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	app := NewAppSender(e.svc.store, func() time.Time { return t0 })
	m, err := app.Send(ctx, card(t, testID(1), 1, "停电通知"))
	if err != nil {
		t.Fatal(err)
	}
	g := newGroup(t, e.svc.store, 1, 2)
	fwd := func(n int, from int64, id, mode string) error {
		_, err := e.svc.Forward(ctx, 1, from, protocol.ConvForwardRequest{ID: testID(n).String(), MsgIDs: []string{id}, Mode: mode, TargetConvIDs: []int64{g}})
		return err
	}
	wantCode(t, fwd(11, m.ConvID, m.ID.String(), "merged"), protocol.CodeInvalidRequest) // 没接上开放平台时取不到名称
	e.svc.apps = appNames{protocol.AppIDNoticeAssistant: "公告助手"}
	wantCode(t, fwd(12, m.ConvID, m.ID.String(), "each"), protocol.CodeInvalidRequest)
	if err := fwd(13, m.ConvID, m.ID.String(), "merged"); err != nil {
		t.Fatal(err)
	}
	p := e.push.pushes[0].msg
	var rec protocol.ChatRecordContent
	var c protocol.CardContent
	if err := json.Unmarshal(p.Content, &rec); err != nil || rec.Title != "公告助手的聊天记录" || len(rec.Items) != 1 || rec.Items[0].SenderKind != protocol.SenderApp ||
		rec.Items[0].SenderName != "公告助手" || json.Unmarshal(rec.Items[0].Content, &c) != nil || c.Title != "停电通知" || len(c.Buttons) != 1 {
		t.Errorf("聊天记录 = %s %v", p.Content, err)
	}
	if err := fwd(14, g, p.ID, "each"); err != nil {
		t.Errorf("再逐条转发 = %v", err)
	}
}

func TestRunPushes(t *testing.T) {
	e := newSendEnv(t)
	app := NewAppSender(e.svc.store, nil)
	for i := range pushBatch + 5 { // 一批推不完的接着推
		if _, err := app.Send(context.Background(), card(t, testID(i+1), 7, "告警")); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { defer close(stopped); e.svc.RunPushes(ctx) }()
	deadline := time.Now().Add(10 * time.Second)
	for count := 0; count < pushBatch+5; {
		if time.Now().After(deadline) {
			t.Fatalf("10 秒只推了 %d 条", count)
		}
		time.Sleep(10 * time.Millisecond)
		e.push.mu.Lock()
		count = len(e.push.pushes)
		e.push.mu.Unlock()
	}
	cancel()
	<-stopped
}

func TestKeyedMsgID(t *testing.T) {
	a := KeyedMsgID(t0, "notice/88/7")
	if b, ok := ParseMsgID(a.String()); !ok || b != a || a != KeyedMsgID(t0, "notice/88/7") {
		t.Errorf("ID = %s", a)
	}
	if a == KeyedMsgID(t0, "notice/88/8") || a == KeyedMsgID(t0.Add(time.Millisecond), "notice/88/7") {
		t.Error("内容不同的 ID 相同")
	}
	if !strings.HasPrefix(NewMsgID(t0).String(), a.String()[:13]) { // 时间部分和随机生成的一致，列表仍按时间排
		t.Errorf("时间部分 = %s", a)
	}
}
