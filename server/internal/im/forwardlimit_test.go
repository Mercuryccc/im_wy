package im

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"im/server/internal/gateway"
	"im/server/internal/kv"
	"im/server/internal/protocol"
)

// bucket 是不补充的令牌桶。
type bucket struct {
	mu   sync.Mutex
	used map[string]int
}

func (b *bucket) Allow(ctx context.Context, name, subject string, lim kv.Limit, now time.Time) (bool, time.Duration, error) {
	return b.AllowN(ctx, name, subject, lim, 1, now)
}

func (b *bucket) AllowN(_ context.Context, name, _ string, lim kv.Limit, n int, _ time.Time) (bool, time.Duration, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.used[name]+n > lim.Count {
		return false, lim.Per * time.Duration(b.used[name]+n-lim.Count) / time.Duration(lim.Count), nil
	}
	b.used[name] += n
	return true, 0, nil
}

func (*bucket) Refund(context.Context, string, string, kv.Limit, time.Time) error { return nil }

const recordID = 5000 // addRecords 放的消息从 testID(recordID + 1) 开始

// addRecords 往会话 conv 的末尾放 n 条约 240 KB 的聊天记录，返回它们的消息 ID。一个用例只能用一次。
func (e *sendEnv) addRecords(t *testing.T, conv int64, n int) []string {
	t.Helper()
	item := protocol.ChatRecordItem{SenderKind: "user", SenderName: "用户1", Kind: "text", Content: json.RawMessage(`{"text":"` + strings.Repeat("长", 5000) + `"}`), SentAt: t0}
	content := jsonString(protocol.ChatRecordContent{Title: "评审群的聊天记录", Items: slices.Repeat([]protocol.ChatRecordItem{item}, 16)})
	e.exec(t, `INSERT INTO messages (conv_id, seq, id, sender_kind, sender_id, kind, content, content_text, hlc, created_at, origin)
		WITH RECURSIVE s AS (SELECT 1 AS n UNION ALL SELECT n + 1 FROM s WHERE n < ?)
		SELECT c.id, c.max_seq + s.n, UUID_TO_BIN(CONCAT('0193f2c4-0000-7000-8000-', LPAD(HEX(s.n + ?), 12, '0'))), 'user', 2, 'chat_record', ?, '评审群的聊天记录 长', 1, ?, 'online' FROM s JOIN conversations c ON c.id = ?`,
		n, recordID, content, t0, conv)
	e.exec(t, "UPDATE conversations SET max_seq = max_seq + ? WHERE id = ?", n, conv)
	out := make([]string, n)
	for i := range out {
		out[i] = testID(recordID + i + 1).String()
	}
	return out
}

func (e *sendEnv) forward(conv int64, n int, mode string, ids []string, targets ...int64) (*protocol.ConvForwardResponse, error) {
	return e.svc.Forward(context.Background(), 1, conv, protocol.ConvForwardRequest{ID: testID(n).String(), MsgIDs: ids, Mode: mode, TargetConvIDs: targets})
}

// 逐条转发的文件和图片按条数乘目标数限频；文字、合并转发不算。
func TestForwardFilesLimit(t *testing.T) {
	e := newSendEnv(t)
	e.withFiles(t)
	g := newGroup(t, e.svc.store, 1, 2)
	var ids []string
	for i, kind := range []string{"file", "image", "file"} {
		id := e.addFile(t, 1, "chat", g, []string{"方案.docx", "图.png", "说明.txt"}[i], 100)
		content := fmt.Sprintf(`{"file":{"id":%d},"width":1,"height":1}`, id)
		if kind == "file" {
			content = fmt.Sprintf(`{"file":{"id":%d}}`, id)
		}
		if _, err := e.send(1, g, i+1, kind, content); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, testID(i+1).String())
	}
	if _, err := e.send(1, g, 4, "text", `{"text":"好"}`); err != nil {
		t.Fatal(err)
	}
	a, b := newGroup(t, e.svc.store, 1, 3), newGroup(t, e.svc.store, 1, 3)
	limits := &bucket{used: map[string]int{"conv.forward_files": limitForwardFiles.Count - 10}} // 还剩 10 个
	e.svc.limiter = limits
	if _, err := e.forward(g, 100, "each", append(ids, testID(4).String()), a, b); err != nil || limits.used["conv.forward_files"] != limitForwardFiles.Count-4 {
		t.Fatalf("3 个文件发到 2 个会话 = %v，算了 %d 个", err, limits.used["conv.forward_files"]-limitForwardFiles.Count+10)
	}
	var fe *Error
	if _, err := e.forward(g, 101, "each", ids, a, b); !errors.As(err, &fe) || fe.Body.Code != protocol.CodeRateLimited || !strings.Contains(jsonString(fe.Body.Details), "retry_after") {
		t.Errorf("超过以后 = %v", err)
	}
	if _, err := e.forward(g, 102, "merged", ids, a, b); err != nil {
		t.Errorf("合并转发 = %v", err)
	}
	if _, err := e.forward(g, 103, "each", []string{testID(4).String()}, a, b); err != nil {
		t.Errorf("转发文字 = %v", err)
	}
	if n := protocol.ConvForwardMaxTargets * protocol.ConvForwardMaxMsgs; n > limitForwardFiles.Count {
		t.Errorf("一次最多 %d 个，放不进桶里", n)
	}
}

// 反复发同一个文件和逐条转发合用一份限额；刚上传的、表情、重发同一条不算。补传也一样，超过时整帧稍后再传，不是拒绝。
func TestReuseFileLimit(t *testing.T) {
	e := newOfflineEnv(t)
	e.withFiles(t)
	g := newGroup(t, e.svc.store, 1, 2)
	limits := &bucket{used: map[string]int{"conv.forward_files": limitForwardFiles.Count - 2}} // 还剩 2 个
	e.svc.limiter = limits
	left := func(what string, want int) {
		t.Helper()
		if n := limitForwardFiles.Count - limits.used["conv.forward_files"]; n != want {
			t.Errorf("%s以后还剩 %d 个，应为 %d", what, n, want)
		}
	}
	limited := func(what string, err error) {
		t.Helper()
		var fe *Error
		if !errors.As(err, &fe) || fe.Body.Code != protocol.CodeRateLimited || !strings.Contains(jsonString(fe.Body.Details), "retry_after") {
			t.Errorf("%s = %v，应为稍后再试", what, err)
		}
	}
	send := func(n int, kind string, id int64) error {
		content := fmt.Sprintf(`{"file":{"id":%d},"width":1,"height":1}`, id)
		if kind == protocol.MsgKindFile {
			content = fmt.Sprintf(`{"file":{"id":%d}}`, id)
		}
		_, err := e.send(1, g, n, kind, content)
		return err
	}
	doc, photo := e.upload(t, 1, g, "说明.txt", "内容"), e.upload(t, 1, g, "图.png", "照片")
	if err := errors.Join(send(1, "file", doc), send(2, "image", photo)); err != nil {
		t.Fatal(err)
	}
	left("第一次发", 2)
	if err := errors.Join(send(3, "file", doc), send(4, "image", photo)); err != nil {
		t.Fatal(err)
	}
	left("再发一次", 0)
	limited("用完以后再发文件", send(5, "file", doc))
	limited("用完以后再发图片", send(5, "image", photo))
	png := e.addPNG(t, 1, "表情.png", 10, 10)
	if err := errors.Join(send(3, "file", doc), send(6, "file", e.upload(t, 1, g, "新的.txt", "新的")), send(7, "sticker", png), send(8, "sticker", png)); err != nil {
		t.Errorf("重发、新上传的、表情 = %v", err)
	}

	sync := func(n int, name string, id int64) ([]protocol.OfflineSyncResult, error) {
		it := e.sign(t, fileMsg(1, g, n, name, "内容", 0))
		it.FileID = id
		resp, err := e.svc.SyncOffline(t.Context(), gateway.Identity{UserID: 1, DeviceID: "dv_1", Platform: protocol.PlatformWindows}, protocol.OfflineSyncRequest{Items: []protocol.OfflineSyncItem{it}})
		if err != nil {
			return nil, err
		}
		return resp.Results, nil
	}
	_, err := sync(20, "副本.txt", doc)
	limited("补传发过的文件", err)
	if r, err := sync(21, "没带.txt", 0); err != nil || r[0].Result != protocol.OfflineResultCreated {
		t.Errorf("没带文件的 = %+v %v", r, err)
	}
	_, err = sync(21, "没带.txt", doc)
	limited("给已有的消息补上发过的文件", err)
	limits.used["conv.forward_files"] -= 2
	for n, name := range map[int]string{20: "副本.txt", 21: "没带.txt"} {
		if r, err := sync(n, name, doc); err != nil || !r[0].FileAttached {
			t.Errorf("过一会儿重传 %d = %+v %v", n, r, err)
		}
	}
	left("重传", 0)
	if r, err := sync(20, "副本.txt", doc); err != nil || r[0].Result != protocol.OfflineResultExists {
		t.Errorf("已经补好的 = %+v %v", r, err)
	}
	if r, err := sync(22, "刚传的.txt", e.upload(t, 1, g, "刚传的.txt", "内容")); err != nil || !r[0].FileAttached {
		t.Errorf("刚上传的 = %+v %v", r, err)
	}
}

// 转发按每个目标的字节数合计限频：接近上限的内容同时发、接着发都只有第一次写进去；同一请求重试不再算，普通大小的不受影响。
func TestForwardBytesLimit(t *testing.T) {
	e := newSendEnv(t)
	g := newGroup(t, e.svc.store, 1, 2)
	ids := e.addRecords(t, g, 4)
	targets := make([]int64, protocol.ConvForwardMaxTargets)
	for i := range targets {
		targets[i] = newGroup(t, e.svc.store, 1, 3)
	}
	e.svc.limiter = &bucket{used: map[string]int{}}
	var wg sync.WaitGroup
	errs := make([]error, 3)
	for i := range errs {
		wg.Go(func() { _, errs[i] = e.forward(g, 100+i, "each", ids, targets...) })
	}
	wg.Wait()
	done := slices.Index(errs, nil)
	for i := range 5 {
		if i < len(errs) && i == done {
			continue
		}
		err := error(nil)
		if i < len(errs) {
			err = errs[i]
		} else {
			_, err = e.forward(g, 100+i, "each", ids, targets...)
		}
		var fe *Error
		if !errors.As(err, &fe) || fe.Body.Code != protocol.CodeRateLimited || !strings.Contains(jsonString(fe.Body.Details), "retry_after") {
			t.Errorf("第 %d 次 = %v", i+1, err)
		}
	}
	if want := len(ids) * len(targets); done < 0 || len(e.push.pushes) != want {
		t.Fatalf("第 %d 次成功，推了 %d 条，应为 %d", done+1, len(e.push.pushes), want)
	}
	if r, err := e.forward(g, 100+done, "each", ids, targets...); err != nil || len(r.Items) != len(targets) {
		t.Errorf("重试 = %v", err)
	}
	if _, err := e.send(1, g, 200, "text", `{"text":"好"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.forward(g, 201, "each", []string{testID(200).String()}, targets...); err != nil {
		t.Errorf("普通大小的 = %v", err)
	}
}

// 选中的聊天记录明显放不下时，不取内容就拒绝；看不到的不算。合并转发只取标题，选多少条都行。
func TestForwardManyRecords(t *testing.T) {
	e := newSendEnv(t)
	g := newGroup(t, e.svc.store, 1, 2)
	ids := e.addRecords(t, g, protocol.ConvForwardMaxMsgs)
	var r *protocol.ConvForwardResponse
	var err error
	if n := allocated(func() { r, err = e.forward(g, 1000, "merged", ids, g) }); err != nil || r.Items[0].Err != nil || n > 5<<20 {
		t.Fatalf("合并转发 = %s %v，用了 %d 字节内存", jsonString(r), err, n)
	}
	var content, text string
	if err := e.conn.QueryRow("SELECT content, content_text FROM messages WHERE conv_id = ? ORDER BY seq DESC LIMIT 1", g).Scan(&content, &text); err != nil {
		t.Fatal(err)
	}
	var rec protocol.ChatRecordContent
	if err := json.Unmarshal([]byte(content), &rec); err != nil || len(rec.Items) != len(ids) || jsonString(rec.Items[0].Content) != `{"title":"评审群的聊天记录"}` ||
		text != "测试群的聊天记录"+strings.Repeat("\n评审群的聊天记录", len(ids)) {
		t.Errorf("合并的 = %.300s，%.100s，%v", content, text, err)
	}
	// 里面有一条已撤回的：取出来看就会说它不能转发。
	if _, err := e.send(1, g, 1, "text", `{"text":"撤回的"}`); err != nil {
		t.Fatal(err)
	}
	e.exec(t, "UPDATE messages SET recalled_at = ? WHERE conv_id = ? AND kind = 'text'", t0, g)
	var fe *Error
	if _, err := e.forward(g, 1001, "each", append(ids[:20:20], testID(1).String()), g); !errors.As(err, &fe) || jsonString(fe.Body.Details) != `{"fields":{"msg_ids":"too_large"}}` {
		t.Errorf("逐条转发 = %v", err)
	}
	e.exec(t, "UPDATE conversation_members SET joined_seq = 100 WHERE conv_id = ? AND user_id = 1", g)
	if n := allocated(func() { _, err = e.forward(g, 1002, "each", ids, g) }); n > 5<<20 {
		t.Errorf("都看不到时用了 %d 字节内存", n)
	}
	wantCode(t, err, protocol.CodeNotFound)
}

// 给 AI 取材料时聊天记录只取标题、别的只取文字，得到的文字和取完整内容时一样。
func TestTextsBefore(t *testing.T) {
	e := newSendEnv(t)
	ctx := context.Background()
	g := newGroup(t, e.svc.store, 1, 2)
	e.addRecords(t, g, 20)
	file := `{"id":7,"name":"方案.docx","size":3}`
	for i, c := range []struct{ kind, content, text string }{
		{"text", `{"text":"大家好","mentions":[1]}`, "大家好"},
		{"markdown", `{"title":"周报","text":"**本周**"}`, "本周"},
		{"image", `{"file":{"id":8,"name":"a.png","size":3},"width":1,"height":2}`, ""},
		{"file", `{"file":` + file + `}`, "方案.docx"},
		{"sticker", `{"sticker_id":1}`, ""},
		{"link", `{"title":"通知","url":"https://a.example/"}`, "通知"},
		{"card", `{"title":"告警","fields":[{"label":"主机","value":"a"}]}`, "告警"},
		{"system", `{"event":"group_dissolved"}`, ""},
	} {
		e.exec(t, `INSERT INTO messages (conv_id, seq, id, sender_kind, sender_id, kind, content, content_text, hlc, created_at, origin)
			VALUES (?, ?, UUID_TO_BIN(UUID()), 'user', 2, ?, ?, ?, 1, ?, 'online')`, g, 21+i, c.kind, c.content, c.text, t0)
	}
	full, err := e.svc.store.MessagesBefore(ctx, g, 0, 100, 500)
	if err != nil {
		t.Fatal(err)
	}
	brief, err := e.svc.store.TextsBefore(ctx, g, 0, 100, 500)
	if err != nil || len(brief) != len(full) || len(full) != 28 {
		t.Fatalf("%d 条，应为 %d，%v", len(brief), len(full), err)
	}
	size := 0
	for i, m := range brief {
		if size += len(m.Content) + len(m.ContentText); PlainText(m) != PlainText(full[i]) || m.Seq != full[i].Seq || m.ID != full[i].ID {
			t.Errorf("第 %d 条 %s = %q，应为 %q", m.Seq, m.Kind, PlainText(m), PlainText(full[i]))
		}
	}
	if size > 2000 {
		t.Errorf("一共取了 %d 字节", size)
	}
	var lines []Line
	n := allocated(func() {
		lines, err = Reader{Store: e.svc.store, Directory: e.dir}.Lines(ctx, Span{ConvID: g, Before: 100}, 60)
	})
	if err != nil || len(lines) != 27 || lines[0].Text != "[聊天记录] 评审群的聊天记录" || lines[26].Text != "告警\n主机：a" || n > 1<<20 {
		t.Errorf("%d 条 = %v，%v，用了 %d 字节内存", len(lines), lines, err, n)
	}
}

// allocated 返回 f 一共分配了多少字节内存。
func allocated(f func()) uint64 {
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	f()
	runtime.ReadMemStats(&b)
	return b.TotalAlloc - a.TotalAlloc
}
