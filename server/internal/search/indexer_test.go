package search

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"im/server/internal/es"
	"im/server/internal/es/estest"
	"im/server/internal/file"
	"im/server/internal/im"
	"im/server/internal/mysql/mysqltest"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

var t0 = time.Date(2027, 1, 11, 2, 42, 12, 345e6, time.UTC)

// env 是一个 MySQL 测试库加一组带随机前缀的索引；任务不经 RabbitMQ，从 outbox 取出来直接处理。
type env struct {
	conn   *sql.DB
	store  *im.Store
	disk   *file.Disk
	x      *Index
	in     *Indexer
	seq    uint32
	spaces Spaces
}

func newEnv(t *testing.T) *env {
	t.Helper()
	conn := mysqltest.New(t)
	c, prefix := estest.New(t)
	kek, err := file.NewKEK(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	disk, err := file.NewDisk(t.TempDir(), kek)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{conn: conn, store: im.NewStore(conn), disk: disk, x: NewIndex(c, prefix)}
	e.store.OnChange = MessageChanged
	e.in = NewIndexer(conn, e.x, file.New(file.Config{DB: conn, Disk: disk}), nil, nil)
	return e
}

func (e *env) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := e.conn.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

// group 建一个群，成员都是建群时加入的，第一个是群主。
func (e *env) group(t *testing.T, users ...int64) int64 {
	t.Helper()
	var ms []im.Member
	for i, u := range users {
		role := protocol.ConvRoleMember
		if i == 0 {
			role = protocol.ConvRoleOwner
		}
		ms = append(ms, im.Member{UserID: u, Role: role, JoinedAt: t0})
	}
	id, err := e.store.CreateConv(context.Background(), im.Conv{Type: protocol.ConvTypeGroup, Name: "测试群", OwnerID: users[0], CreatedAt: t0}, ms)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// send 写一条消息；同一秒里先后写的，时间依次晚一毫秒。
func (e *env) send(t *testing.T, conv, sender int64, kind, text string) im.Message {
	t.Helper()
	e.seq++
	id := im.MsgID{0x01, 0x93, 6: 0x70, 8: 0x80}
	binary.BigEndian.PutUint32(id[12:], e.seq)
	content, _ := json.Marshal(protocol.TextContent{Text: text})
	m, _, err := e.store.Append(context.Background(), im.Message{ConvID: conv, ID: id, SenderKind: protocol.SenderUser, SenderID: sender,
		Kind: kind, Content: content, ContentText: text, HLC: int64(e.seq), CreatedAt: t0.Add(time.Duration(e.seq) * time.Millisecond),
		Origin: protocol.MsgOriginOnline}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func (e *env) recall(t *testing.T, m im.Message) {
	t.Helper()
	ev := im.Message{ID: im.MsgID{0x02, 15: byte(m.Seq)}, SenderKind: protocol.SenderSystem, Kind: protocol.MsgKindSystem, //nolint:gosec // 序号很小
		Content: json.RawMessage(`{}`), CreatedAt: t0, Origin: protocol.MsgOriginOnline}
	if _, done, err := e.store.Recall(context.Background(), m, protocol.SenderUser, m.SenderID, t0, ev, nil); err != nil || !done {
		t.Fatalf("撤回 = %v，%v", done, err)
	}
}

// tasks 取走 outbox 里的建索引任务，别的丢掉。
func (e *env) tasks(t *testing.T) []*task.Task {
	t.Helper()
	out := e.take(t, QueueIndex)
	e.exec(t, "DELETE FROM outbox")
	return out
}

func (e *env) take(t *testing.T, queue string) []*task.Task {
	t.Helper()
	rows, err := e.conn.Query("SELECT kind, payload, created_at FROM outbox WHERE queue = ? ORDER BY id", queue)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []*task.Task
	for rows.Next() {
		x := &task.Task{}
		var p []byte
		var at time.Time
		if err := rows.Scan(&x.Kind, &p, &at); err != nil {
			t.Fatal(err)
		}
		x.Payload, x.Since = p, task.Since(p, at)
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	e.exec(t, "DELETE FROM outbox WHERE queue = ?", queue)
	return out
}

func (e *env) handle(t *testing.T, tasks []*task.Task) {
	t.Helper()
	errs, err := e.in.handle(context.Background(), tasks)
	if err := errors.Join(append(errs, err)...); err != nil {
		t.Fatal(err)
	}
}

// index 处理全部待建索引的任务，再补上文件的正文，并刷新让它们可搜。
func (e *env) index(t *testing.T) {
	t.Helper()
	e.handle(t, e.take(t, QueueIndex))
	if err := e.fillTexts(t); err != nil {
		t.Fatal(err)
	}
	e.exec(t, "DELETE FROM outbox")
	for _, f := range families {
		e.x.refresh(t, f)
	}
}

// fillTexts 处理一批补正文的任务，返回各任务的错误。
func (e *env) fillTexts(t *testing.T) error {
	t.Helper()
	errs, err := e.in.handleTexts(context.Background(), e.take(t, QueueText))
	return errors.Join(append(errs, err)...)
}

func (e *env) source(t *testing.T, f *family, id string) map[string]any {
	t.Helper()
	var res struct {
		Hits struct {
			Hits []struct {
				Source map[string]any `json:"_source"`
			} `json:"hits"`
		} `json:"hits"`
	}
	if err := e.x.es.Do(context.Background(), "POST", "/"+e.x.alias(f)+"/_search", obj{"query": obj{"ids": obj{"values": []string{id}}}}, &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Hits.Hits) == 0 {
		return nil
	}
	return res.Hits.Hits[0].Source
}

func TestIndexMessages(t *testing.T) {
	e := newEnv(t)
	conv := e.group(t, 1, 2)
	m := e.send(t, conv, 1, protocol.MsgKindText, "明天\uE000上午评审")
	sticker := e.send(t, conv, 1, protocol.MsgKindSticker, "")
	first := e.tasks(t)
	if len(first) != 1 {
		t.Fatalf("有 %d 个任务，应为 1 个：没有检索文本的不用建索引", len(first))
	}
	if s := KindMessage.Summary(first[0].Payload); !strings.HasPrefix(s, "消息 ") || strings.Contains(string(first[0].Payload), "评审") {
		t.Errorf("任务说明 %q，内容 %s；不能带正文", s, first[0].Payload)
	}
	e.handle(t, first)
	e.index(t)
	got := e.source(t, messages, m.ID.String())
	if got["text"] != "明天上午评审" || got["recalled"] != false || got["seq"] != float64(m.Seq) || got["conv_id"] != float64(conv) {
		t.Errorf("文档 = %v", got)
	}
	if e.source(t, messages, sticker.ID.String()) != nil {
		t.Error("表情不该进索引")
	}

	e.recall(t, m)
	e.index(t)
	if got := e.source(t, messages, m.ID.String()); got["recalled"] != true {
		t.Errorf("撤回后的文档 = %v", got)
	}
	// 撤回前读到的旧内容晚到，不能把“已撤回”盖掉
	old := messageDocumentOf(m)
	e.x.mustWrite(t, old)
	e.x.refresh(t, messages)
	if got := e.source(t, messages, m.ID.String()); got["recalled"] != true {
		t.Errorf("旧内容晚到后的文档 = %v", got)
	}
	e.handle(t, first) // 重复投递
}

func messageDocumentOf(m im.Message) document {
	return document{family: messages, at: m.CreatedAt, id: m.ID.String(), version: 1, body: obj{"id": m.ID.String(), "conv_id": m.ConvID, "seq": m.Seq,
		"created_at": m.CreatedAt.UnixMilli(), "recalled": false, "text": m.ContentText}}
}

func TestIndexerErrors(t *testing.T) {
	e := newEnv(t)
	bad := &task.Task{Kind: KindMessage.Name, Payload: json.RawMessage(`{"id":"x"}`)}
	gone := &task.Task{Kind: KindMessage.Name, Payload: json.RawMessage(`{"id":"01930000-0000-7000-8000-0000000000ff"}`)}
	errs, err := e.in.handle(context.Background(), []*task.Task{bad, gone})
	if err != nil || errs[0] == nil || errs[1] != nil {
		t.Errorf("结果 = %v，%v；坏任务应出错，已清理的消息不用建", errs, err)
	}

	// Elasticsearch 停了：整批留着，不算失败
	e.send(t, e.group(t, 1), 1, protocol.MsgKindText, "你好")
	e.in.x = NewIndex(es.New("http://127.0.0.1:1", "", ""), "")
	if _, err := e.in.handle(context.Background(), e.tasks(t)); !errors.Is(err, es.ErrUnavailable) || !task.IsHold(err) {
		t.Errorf("err = %v，应为 Hold", err)
	}
}
