package search

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"im/server/internal/auth"
	"im/server/internal/db"
	"im/server/internal/es"
	"im/server/internal/im"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// 写入链路：业务事务里写一条 outbox（只带 ID）→ RabbitMQ 的 search.index 队列 → im-worker 每满 200 条或每隔 1 秒，
// 从 MySQL 读这些对象现在的样子，整份写进索引。所以任务重复、乱序都无害：文档带版本，旧的盖不掉新的。

// QueueIndex 是建索引队列的短名。
const QueueIndex = "search.index"

// KindMessage 是建消息索引的任务：消息写入或撤回之后。
var KindMessage = task.Kind{Name: "search.index_message", Queue: QueueIndex, Summary: func(p []byte) string {
	var j messageJob
	_ = json.Unmarshal(p, &j)
	return fmt.Sprintf("消息 %d:%d", j.Conv, j.Seq)
}}

type messageJob struct {
	Conv int64  `json:"conv"`
	Seq  int64  `json:"seq"`
	ID   string `json:"id"`
}

// MessageChanged 在写消息或撤回的事务里安排建索引，接在 im.Store.OnChange 上。没有检索文本的消息不进索引。
func MessageChanged(ctx context.Context, q *db.Queries, m im.Message) error {
	if !indexable(m.Kind, m.ContentText) {
		return nil
	}
	_, err := task.EnqueueTo(ctx, q, KindMessage, messageJob{Conv: m.ConvID, Seq: m.Seq, ID: m.ID.String()}, time.Now())
	return err
}

// indexable 报告消息要不要进索引：system 消息和没有检索文本的（表情）不进。
func indexable(kind, text string) bool { return kind != protocol.MsgKindSystem && text != "" }

// Indexer 消费建索引的任务（im-worker 里运行）。
type Indexer struct {
	q      *db.Queries
	x      *Index
	texts  Texts
	people Directory
	log    *slog.Logger

	// Auditor 写操作日志；不设时写进服务日志。
	Auditor auth.Auditor
	// Backlog 返回搜索索引、知识库索引两个队列里还没做的任务数，对账前等它做完；nil 表示不等。
	Backlog func(ctx context.Context) (int64, error)

	probeMax, stepMax time.Duration
}

// NewIndexer 返回 Indexer。dir 为 nil 时不建人员索引。
func NewIndexer(conn *sql.DB, x *Index, texts Texts, dir Directory, log *slog.Logger) *Indexer {
	if log == nil {
		log = slog.Default()
	}
	return &Indexer{q: db.New(conn), x: x, texts: texts, people: dir, Auditor: auth.LogAuditor{Log: log}, log: log, probeMax: probeMax, stepMax: stepMax}
}

// RegisterTasks 登记搜索索引队列和定时任务。
func (s *Indexer) RegisterTasks(reg *task.Registry) {
	reg.HandleBatch(task.QueueConfig{Name: QueueIndex, Label: "搜索索引"}, s.handle, KindMessage, KindFile, KindFilesGone, KindNotice, KindEntry)
	reg.HandleBatch(task.QueueConfig{Name: QueueKB, Label: "AI 知识库索引", Batch: kbBatch}, s.handleKB, KindKB)
	reg.AddJob(task.Job{Kind: protocol.MonitorJobSearchReconcile, Label: "搜索索引对账", At: reconcileAt, Run: s.reconcile})
	reg.AddJob(task.Job{Kind: protocol.MonitorJobSearchReindex, Label: "搜索索引重建", Run: s.reindex})
	reg.AddJob(task.Job{Kind: protocol.MonitorJobAIKBRebuild, Label: "AI 知识库重建", Run: s.rebuildKB})
}

// batch 是一批任务和它们要写的文档；owner[i] 是 docs[i] 属于第几个任务。
type batch struct {
	tasks []*task.Task
	errs  []error
	docs  []document
	owner []int
}

func (b *batch) add(i int, d document) {
	b.docs = append(b.docs, d)
	b.owner = append(b.owner, i)
}

func (s *Indexer) handle(ctx context.Context, tasks []*task.Task) ([]error, error) {
	b := &batch{tasks: tasks, errs: make([]error, len(tasks))}
	byMsg, ids := messageTasks(b)
	if err := s.loadMessages(ctx, b, byMsg, ids); err != nil {
		return nil, err
	}
	if err := s.loadFiles(ctx, b, byMsg, ids); err != nil {
		return nil, err
	}
	if err := s.loadEntries(ctx, b); err != nil {
		return nil, err
	}
	loadGone(b)
	byNotice, notices := noticeTasks(b)
	if err := s.loadNotices(ctx, b, byNotice, notices); err != nil {
		return nil, err
	}
	return s.finish(ctx, b)
}

// finish 写好一批文档，返回各任务的结果。
func (s *Indexer) finish(ctx context.Context, b *batch) ([]error, error) {
	if len(b.docs) == 0 {
		return b.errs, nil
	}
	errs, err := s.x.write(ctx, b.docs)
	if err := errors.Join(append(errs, err)...); errors.Is(err, es.ErrUnavailable) {
		return nil, task.Hold(err) // Elasticsearch 停了或太忙：整批等它恢复，不进死信
	}
	if err != nil {
		return nil, err
	}
	for i, err := range errs {
		b.errs[b.owner[i]] = errors.Join(b.errs[b.owner[i]], err)
	}
	return b.errs, nil
}

// messageTasks 解出这批里的消息任务：消息 ID（16 字节）→ 第几个任务，和不重复的 ID。
func messageTasks(b *batch) (want map[string][]int, ids [][]byte) {
	want = map[string][]int{}
	for i, t := range b.tasks {
		if t.Kind != KindMessage.Name {
			continue
		}
		var j messageJob
		if b.errs[i] = t.Decode(&j); b.errs[i] != nil {
			continue
		}
		id, ok := im.ParseMsgID(j.ID)
		if !ok {
			b.errs[i] = task.Permanent(errors.New("search: 消息 ID 不对"))
			continue
		}
		key := string(id[:])
		if want[key] == nil {
			ids = append(ids, id[:])
		}
		want[key] = append(want[key], i)
	}
	return want, ids
}

func (s *Indexer) loadMessages(ctx context.Context, b *batch, want map[string][]int, ids [][]byte) error {
	if len(ids) == 0 {
		return nil
	}
	rows, err := s.q.MessagesToIndex(ctx, ids)
	if err != nil {
		return fmt.Errorf("读要建索引的消息：%w", err)
	}
	for _, r := range rows { // 查不到的已被清理，不用建
		if !indexable(r.Kind, r.ContentText) {
			continue
		}
		for _, i := range want[string(r.ID)] {
			b.add(i, messageDocument(r))
		}
	}
	return nil
}

func msgID(b []byte) string { return im.MsgID(b).String() }

// messageVersion 是消息文档的版本：1 是没撤回的，2 是撤回后的。
func messageVersion(recalled bool) int64 {
	if recalled {
		return 2
	}
	return 1
}

// messageDocument 是一条消息的索引文档。撤回只标记，查询时排除。
func messageDocument(r db.MessagesToIndexRow) document {
	id := msgID(r.ID)
	return document{family: messages, at: r.CreatedAt, id: id, version: messageVersion(r.RecalledAt.Valid), body: obj{
		"id": id, "conv_id": r.ConvID, "seq": r.Seq, "sender_kind": r.SenderKind, "sender_id": r.SenderID,
		"created_at": r.CreatedAt.UnixMilli(), "recalled": r.RecalledAt.Valid, "text": clean(r.ContentText),
	}}
}
