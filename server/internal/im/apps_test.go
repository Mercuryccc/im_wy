package im

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	n, err := e.svc.pushPending(context.Background(), map[int64]bool{})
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

func TestAppUpdateCard(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	app := NewAppSender(e.svc.store, func() time.Time { return t0 })
	m, err := app.Send(ctx, card(t, testID(1), 7, "磁盘使用率超过 90%"))
	if err != nil {
		t.Fatal(err)
	}
	var indexed []string
	e.svc.store.OnChange = func(_ context.Context, _ *db.Queries, m Message) error {
		indexed = append(indexed, m.ContentText)
		return nil
	}
	fixed := protocol.CardContent{Title: "磁盘使用率", Status: &protocol.CardStatus{Text: "已恢复", Tone: protocol.ToneOK}}
	got, members, err := app.UpdateCard(ctx, 2, m.ID, fixed)
	if err != nil || got.Seq != m.Seq || !slices.Equal(members, []int64{7}) || !slices.Equal(indexed, []string{"磁盘使用率"}) {
		t.Fatalf("改卡片 = %+v %v %v %v", got, members, indexed, err)
	}
	stored, err := e.svc.store.Message(ctx, m.ConvID, m.Seq)
	var c protocol.CardContent
	if err != nil || json.Unmarshal(stored.Content, &c) != nil || !reflect.DeepEqual(c, fixed) || stored.ContentText != "磁盘使用率" || stored.HLC != m.HLC || !stored.CreatedAt.Equal(m.CreatedAt) {
		t.Errorf("库里的 = %+v %v", stored, err)
	}
	text, err := app.Send(ctx, AppMessage{ID: testID(2), AppID: 2, UserID: 7, Kind: "text", Content: json.RawMessage(`{"text":"a"}`), Text: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if err := app.Recall(ctx, 2, m.ID); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		app  int64
		id   MsgID
		want error
	}{{1001, m.ID, ErrNotFound}, {2, testID(9), ErrNotFound}, {2, text.ID, ErrNotCard}, {2, m.ID, ErrRecalled}} {
		if _, _, err := app.UpdateCard(ctx, c.app, c.id, fixed); !errors.Is(err, c.want) {
			t.Errorf("%d 改 %s = %v，应为 %v", c.app, c.id, err, c.want)
		}
	}
}

type appNames map[int64]string

func (a appNames) Names(context.Context, []int64) (map[int64]string, error) { return a, nil }

func (a appNames) RobotNames(context.Context, []int64) (map[int64]string, error) {
	return map[int64]string{12: "告警机器人"}, nil
}

// 应用发的文字、图片能逐条转发；链接只能合并转发，配图换成目标会话的文件记录，带链接的聊天记录还能再逐条转发。
func TestForwardAppFiles(t *testing.T) {
	e := newSendEnv(t)
	e.withFiles(t)
	e.svc.apps = appNames{1001: "监控告警"}
	ctx := context.Background()
	app := NewAppSender(e.svc.store, func() time.Time { return t0 })
	send := func(n int, kind, content string) Message {
		t.Helper()
		m, err := app.Send(ctx, AppMessage{ID: testID(n), AppID: 1001, UserID: 1, Kind: kind, Content: json.RawMessage(content), Text: "文字"})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	text := send(1, "text", `{"text":"磁盘满了"}`)
	pic := e.addFile(t, 1001, "chat", text.ConvID, "曲线.png", 2048)
	image := send(2, "image", fmt.Sprintf(`{"file":{"id":%d,"name":"曲线.png"},"width":4,"height":3}`, pic))
	link := send(3, "link", fmt.Sprintf(`{"title":"周报","url":"https://a.local/","image":{"id":%d,"name":"曲线.png"}}`, pic))
	plain := send(4, "link", `{"title":"没有配图","url":"https://a.local/"}`)
	e.exec(t, "UPDATE files SET uploader_kind = 'app', msg_id = ? WHERE id = ?", image.ID[:], pic)
	g, h := newGroup(t, e.svc.store, 1, 2), newGroup(t, e.svc.store, 1, 3)
	fwd := func(n int, from, to int64, mode string, ms ...string) error {
		_, err := e.svc.Forward(ctx, 1, from, protocol.ConvForwardRequest{ID: testID(n).String(), MsgIDs: ms, Mode: mode, TargetConvIDs: []int64{to}})
		return err
	}
	wantCode(t, fwd(11, link.ConvID, g, "each", link.ID.String()), protocol.CodeInvalidRequest)
	if err := errors.Join(fwd(12, text.ConvID, g, "each", text.ID.String(), image.ID.String()), fwd(13, text.ConvID, g, "merged", link.ID.String(), plain.ID.String())); err != nil {
		t.Fatal(err)
	}
	last := e.push.pushes[2].msg
	if err := fwd(14, g, h, "each", last.ID); err != nil {
		t.Fatal(err)
	}
	seen := map[int64]bool{pic: true}
	check := func(conv int64, id int64) {
		t.Helper()
		var n int
		if err := e.conn.QueryRow("SELECT COUNT(*) FROM files WHERE id = ? AND conv_id = ? AND uploader_kind = 'user' AND uploader_id = 1 AND msg_id IS NOT NULL", id, conv).Scan(&n); err != nil || n != 1 || seen[id] {
			t.Errorf("会话 %d 的文件记录 %d 不对：%d %v", conv, id, n, err)
		}
		seen[id] = true
	}
	var img protocol.ImageContent
	if p := e.push.pushes[1].msg; p.SenderKind != protocol.SenderUser || p.SenderID != 1 || json.Unmarshal(p.Content, &img) != nil {
		t.Errorf("逐条转发的图片 = %+v", p)
	}
	check(g, img.File.ID)
	for conv, p := range map[int64]protocol.Message{g: last, h: e.push.pushes[3].msg} {
		var rec protocol.ChatRecordContent
		var a, b protocol.LinkContent
		if err := json.Unmarshal(p.Content, &rec); err != nil || len(rec.Items) != 2 || rec.Items[0].SenderName != "监控告警" || json.Unmarshal(rec.Items[0].Content, &a) != nil ||
			a.Title != "周报" || a.Image == nil || json.Unmarshal(rec.Items[1].Content, &b) != nil || b.Title != "没有配图" || b.Image != nil {
			t.Fatalf("聊天记录 = %s %v", p.Content, err)
		}
		check(conv, a.Image.ID)
	}
	e.exec(t, "DELETE FROM files WHERE id = ?", pic) // 配图过了保留期：和图片消息一样，不能再转发
	wantCode(t, fwd(15, link.ConvID, g, "merged", link.ID.String()), protocol.CodeInvalidRequest)
}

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

// 群机器人发的文字带 @ 的人，能逐条转发；卡片只能合并转发，条目用机器人的名称，不会当成同号的用户或应用。
func TestRobotMessages(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	g, to := newGroup(t, e.svc.store, 1, 7, 8), newGroup(t, e.svc.store, 1, 2)
	bot := NewAppSender(e.svc.store, func() time.Time { return t0 })
	text := AppMessage{ID: testID(1), RobotID: 12, GroupID: g, Kind: protocol.MsgKindText, Content: json.RawMessage(`{"text":"磁盘满了","mentions":[7]}`), Text: "磁盘满了", Mentions: []int64{7}}
	m, err := bot.Send(ctx, text)
	if err != nil || m.SenderKind != protocol.SenderRobot || m.SenderID != 12 || m.ConvID != g {
		t.Fatalf("机器人发的 = %+v %v", m, err)
	}
	if again, err := bot.Send(ctx, text); err != nil || again.Seq != m.Seq {
		t.Errorf("重试 = %+v %v", again, err)
	}
	for user, want := range map[int64]int64{7: m.Seq, 8: 0} {
		if x, err := e.svc.store.Member(ctx, g, user); err != nil || x.MentionSeq != want {
			t.Errorf("%d 的 @ 序号 = %d %v", user, x.MentionSeq, err)
		}
	}
	if _, err := bot.Message(ctx, 12, m.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("同号的应用不应认得机器人的消息：%v", err)
	}
	c := card(t, testID(2), 0, "磁盘告警")
	c.AppID, c.RobotID, c.GroupID = 0, 12, g
	if _, err := bot.Send(ctx, c); err != nil {
		t.Fatal(err)
	}
	e.svc.apps = appNames{12: "同号的应用"}
	e.pending(t)
	e.push.pushes = nil
	fwd := func(n int, mode string, ids ...string) error {
		_, err := e.svc.Forward(ctx, 1, g, protocol.ConvForwardRequest{ID: testID(n).String(), MsgIDs: ids, Mode: mode, TargetConvIDs: []int64{to}})
		return err
	}
	if err := fwd(11, "each", testID(1).String()); err != nil {
		t.Fatal(err)
	}
	if got := string(e.push.pushes[0].msg.Content); got != `{"text":"磁盘满了"}` {
		t.Errorf("逐条转发 = %s", got)
	}
	wantCode(t, fwd(12, "each", testID(2).String()), protocol.CodeInvalidRequest)
	if err := fwd(13, "merged", testID(1).String(), testID(2).String()); err != nil {
		t.Fatal(err)
	}
	var rec protocol.ChatRecordContent
	if err := json.Unmarshal(e.push.pushes[1].msg.Content, &rec); err != nil || len(rec.Items) != 2 {
		t.Fatalf("聊天记录 = %+v %v", rec, err)
	}
	for _, it := range rec.Items {
		if it.SenderKind != protocol.SenderRobot || it.SenderName != "告警机器人" {
			t.Errorf("条目 = %+v", it)
		}
	}

	// 群主随时能撤回机器人发的，普通成员不能；撤回的事件写明原来是机器人发的。
	e.svc.now = func() time.Time { return t0.Add(time.Hour) }
	req := protocol.MsgRecallRequest{ConvID: g, MsgID: testID(1).String()}
	_, err = e.svc.Recall(ctx, 7, req)
	wantCode(t, err, protocol.CodeForbidden)
	e.push.pushes = nil
	if r, err := e.svc.Recall(ctx, 1, req); err != nil || r.Recalled.By != 1 {
		t.Fatalf("群主撤回 = %+v %v", r, err)
	}
	var sys protocol.SystemContent
	if err := json.Unmarshal(e.push.pushes[0].msg.Content, &sys); err != nil || sys.Event != protocol.SysEventRecall || sys.ActorID != 1 || sys.MsgSenderKind != protocol.SenderRobot || sys.MsgSenderID != 12 {
		t.Errorf("撤回的事件 = %+v %v", sys, err)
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

// 有人抢先用算出来的 ID 发了别的消息，卡片照样送到；真的是重试时不再发。
func TestAppSendTakenID(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	g := newGroup(t, e.svc.store, 5, 6)
	if _, err := e.send(5, g, 1, "text", `{"text":"占住"}`); err != nil {
		t.Fatal(err)
	}
	app := NewAppSender(e.svc.store, func() time.Time { return t0 })
	m, err := app.Send(ctx, card(t, testID(1), 7, "停电通知"))
	if err != nil || m.ID == testID(1) || m.ConvID == g || m.Kind != protocol.MsgKindCard {
		t.Fatalf("ID 被占用时 = %+v %v", m, err)
	}
	if other, err := app.Send(ctx, card(t, m.ID, 8, "停电通知")); err != nil || other.ID == m.ID || other.ConvID == m.ConvID {
		t.Errorf("ID 是发给别人的那条时 = %+v %v", other, err)
	}
	if again, err := app.Send(ctx, card(t, m.ID, 7, "停电通知")); err != nil || again.ID != m.ID || again.Seq != 1 {
		t.Errorf("重试 = %+v %v", again, err)
	}
	if n := e.pending(t); n != 2 {
		t.Errorf("要推送 %d 条", n)
	}
}

// 推过以后删不掉时不能连着重推，恢复后只删除。
func TestPushDeleteFails(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	app := NewAppSender(e.svc.store, nil)
	for i := range pushBatch {
		if _, err := app.Send(ctx, card(t, testID(i+1), 7, "告警")); err != nil {
			t.Fatal(err)
		}
	}
	e.exec(t, "CREATE TRIGGER keep BEFORE DELETE ON message_pushes FOR EACH ROW SIGNAL SQLSTATE '45000'")
	pushed := map[int64]bool{}
	for range 2 {
		if n, err := e.svc.pushPending(ctx, pushed); n != 0 || err == nil {
			t.Fatalf("删不掉时 = %d %v", n, err)
		}
	}
	if len(e.push.pushes) != pushBatch || len(pushed) != pushBatch {
		t.Errorf("推了 %d 条，记下 %d 条", len(e.push.pushes), len(pushed))
	}
	rctx, cancel := context.WithTimeout(ctx, pushPoll/2) // 出错后要等，不能马上再来
	defer cancel()
	e.svc.RunPushes(rctx)
	if n := len(e.push.pushes); n != 2*pushBatch {
		t.Errorf("半秒里一共推了 %d 条", n-pushBatch)
	}
	e.exec(t, "DROP TRIGGER keep")
	if n, err := e.svc.pushPending(ctx, pushed); n != pushBatch || err != nil || len(e.push.pushes) != 2*pushBatch || len(pushed) != 0 {
		t.Errorf("恢复后 = %d %v，推了 %d 条", n, err, len(e.push.pushes))
	}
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

// 发到群里：在群里的人都收到，离开了的收不到；同一 ID 只写一次。应用只能取到自己发的消息。
func TestAppSendGroup(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	g := newGroup(t, e.svc.store, 1, 7, 8)
	e.exec(t, "UPDATE conversation_members SET status = 'left', left_seq = 0 WHERE conv_id = ? AND user_id = 8", g)
	app := NewAppSender(e.svc.store, func() time.Time { return t0 })
	am := card(t, testID(1), 0, "磁盘告警")
	am.AppID, am.GroupID = 1001, g
	m, err := app.Send(ctx, am)
	if err != nil || m.ConvID != g {
		t.Fatalf("发到群里 = %+v %v", m, err)
	}
	if again, err := app.Send(ctx, am); err != nil || again.Seq != m.Seq {
		t.Errorf("重试 = %+v %v", again, err)
	}
	if n := e.pending(t); n != 1 || !slices.Equal(e.push.pushes[0].users, []int64{1, 7}) {
		t.Errorf("处理了 %d 条，推送 %+v", n, e.push.pushes)
	}
	if got, err := app.Message(ctx, 1001, m.ID); err != nil || got.ConvID != g {
		t.Errorf("自己发的 = %+v %v", got, err)
	}
	if _, err := app.Message(ctx, 1002, m.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("别的应用发的 = %v", err)
	}
	if _, err := app.Message(ctx, 1001, testID(9)); !errors.Is(err, ErrNotFound) {
		t.Errorf("没有的 = %v", err)
	}
}
