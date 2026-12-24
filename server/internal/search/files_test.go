package search

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"

	"im/server/internal/db"
	"im/server/internal/file"
	"im/server/internal/im"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// blob 登记一个内容为 data 的 blob。
func (e *env) blob(t *testing.T, data string) file.BlobID {
	t.Helper()
	id, wrapped, err := e.disk.PutBlob([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(data))
	e.exec(t, "INSERT INTO blobs (id, sha256, size, dek_wrapped, created_at) VALUES (?, ?, ?, ?, ?)", id[:], sum[:], len(data), wrapped, t0)
	return id
}

// setText 记下 blob 抽取好的正文，并像 im-worker 那样安排更新索引。
func (e *env) setText(t *testing.T, blob file.BlobID, text string) {
	t.Helper()
	id := e.blob(t, text)
	e.exec(t, "UPDATE blobs SET text_status = 'ready', text_blob_id = ? WHERE id = ?", id[:], blob[:])
	if err := TextReady(context.Background(), db.New(e.conn), blob, true); err != nil {
		t.Fatal(err)
	}
}

// sendFile 发一条文件（或图片）消息，返回消息和文件记录的 ID。
func (e *env) sendFile(t *testing.T, conv, sender int64, kind, name string, blob file.BlobID) (im.Message, int64) {
	t.Helper()
	m := e.send(t, conv, sender, kind, name)
	res, err := e.conn.Exec(`INSERT INTO files (blob_id, name, mime, uploader_kind, uploader_id, purpose, conv_id, msg_id, bound_at, created_at)
		VALUES (?, ?, 'application/octet-stream', 'user', ?, 'chat', ?, ?, ?, ?)`, blob[:], name, sender, conv, m.ID[:], t0, t0)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return m, id
}

// 验收：按文件名和正文都能搜到；同一内容发到两个会话时两条都有正文；撤回后有标记，正文晚到也不会盖掉。
func TestIndexFiles(t *testing.T) {
	e := newEnv(t)
	a, b := e.group(t, 1, 2), e.group(t, 1, 3)
	pdf := e.blob(t, "PDF 原文")
	m1, f1 := e.sendFile(t, a, 1, protocol.MsgKindFile, "季度报告.pdf", pdf)
	_, f2 := e.sendFile(t, b, 1, protocol.MsgKindFile, "副本.pdf", pdf)
	_, rec := e.sendFile(t, a, 1, protocol.MsgKindChatRecord, "聊天记录里的.pdf", pdf)
	e.index(t)
	doc := func(id int64) map[string]any { t.Helper(); return e.source(t, files, strconv.FormatInt(id, 10)) }
	if d := doc(f1); d["name"] != "季度报告.pdf" || d["text"] != nil || d["scope"] != "chat" || d["msg_id"] != m1.ID.String() ||
		d["conv_id"] != float64(a) || d["seq"] != float64(m1.Seq) || d["at"] != float64(m1.CreatedAt.UnixMilli()) {
		t.Errorf("正文还没抽取时的文档 = %v", d)
	}
	if doc(rec) != nil {
		t.Error("聊天记录条目里的文件不进文件搜索")
	}

	nameOnly := e.tasksFor(t, m1)
	e.setText(t, pdf, "锅炉房\uE001巡检安排")
	e.index(t)
	for _, id := range []int64{f1, f2} {
		if d := doc(id); d["text"] != "锅炉房巡检安排" {
			t.Errorf("抽取后的文档 %d = %v", id, d)
		}
	}
	for _, q := range []string{"锅炉房", "巡检"} {
		if n := e.x.count(t, e.x.alias(files), q); n != 2 {
			t.Errorf("按正文搜 %q 有 %d 个，应为 2 个", q, n)
		}
	}

	e.recall(t, m1)
	e.index(t)
	if d := doc(f1); d["recalled"] != true || d["text"] != "锅炉房巡检安排" {
		t.Errorf("撤回后的文档 = %v", d)
	}
	if d := doc(f2); d["recalled"] != false {
		t.Errorf("另一个会话里的文件不受影响：%v", d)
	}
	e.handle(t, nameOnly) // 重复投递：读到的是现在的样子
	e.x.refresh(t, files)
	if d := doc(f1); d["recalled"] != true {
		t.Errorf("重复投递后的文档 = %v", d)
	}
}

// tasksFor 是再投递一次 m 的建索引任务。
func (e *env) tasksFor(t *testing.T, m im.Message) []*task.Task {
	t.Helper()
	p, err := json.Marshal(messageJob{Conv: m.ConvID, Seq: m.Seq, ID: m.ID.String()})
	if err != nil {
		t.Fatal(err)
	}
	return []*task.Task{{Kind: KindMessage.Name, Payload: p}}
}

// 一份正文读不出来时只有它的任务失败，同一批里别的照写。
func TestIndexFileTextError(t *testing.T) {
	e := newEnv(t)
	conv := e.group(t, 1)
	pdf := e.blob(t, "PDF 原文")
	e.setText(t, pdf, "正文")
	var text []byte
	if err := e.conn.QueryRow("SELECT text_blob_id FROM blobs WHERE id = ?", pdf[:]).Scan(&text); err != nil {
		t.Fatal(err)
	}
	if err := e.disk.RemoveBlob(file.BlobID(text)); err != nil {
		t.Fatal(err)
	}
	e.tasks(t) // 发出之前的正文任务，没有文件可更新
	bad, _ := e.sendFile(t, conv, 1, protocol.MsgKindFile, "坏的.pdf", pdf)
	good := e.send(t, conv, 1, protocol.MsgKindText, "照常")
	errs, err := e.in.handle(context.Background(), append(e.tasksFor(t, bad), e.tasksFor(t, good)...))
	if err != nil || errs[0] == nil || errs[1] != nil {
		t.Errorf("结果 = %v，%v；应只有第一个失败", errs, err)
	}
}

func TestFileTaskPayload(t *testing.T) {
	s := &Indexer{}
	b := &batch{tasks: []*task.Task{{Kind: KindFile.Name, Payload: json.RawMessage(`{"blob":"xyz"}`)}}, errs: make([]error, 1)}
	if err := s.loadFiles(context.Background(), b, nil, nil); err != nil || b.errs[0] == nil {
		t.Errorf("blob ID 不对时 = %v，%v；应记为失败", err, b.errs)
	}
	id := strings.Repeat("0a", 16)
	if got := KindFile.Summary([]byte(`{"blob":"` + id + `"}`)); got != "blob "+id {
		t.Errorf("任务说明 = %q", got)
	}
	if _, err := hex.DecodeString(id); err != nil {
		t.Fatal(err)
	}
}

type fakeTexts struct {
	Texts
	reads int
}

func (f *fakeTexts) ReadText(file.BlobID, []byte, int64) (string, error) {
	f.reads++
	if f.reads > 1 {
		return "", errors.New("只该读一次")
	}
	return "正\uE000文\f第二页\f", nil
}

func TestTextCache(t *testing.T) {
	c := &textCache{texts: &fakeTexts{}}
	for range 3 {
		if got, err := c.get(file.BlobID{1}, nil, 1); err != nil || got != "正文\f第二页\f" {
			t.Fatalf("正文 = %q，%v", got, err)
		}
	}
}
