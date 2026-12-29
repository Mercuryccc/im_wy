package search

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"im/server/internal/db"
	"im/server/internal/file"
	"im/server/internal/protocol"
	"im/server/internal/task"
)

// 文件索引（docs/api/http/search.md「GET /api/v1/search/files」）：聊天文件每条文件记录一份文档，随所在消息一起建。文件库的文件见 entries.go。
// 有变化时先写不带正文的（文件名和位置），再由 search.index_text 队列写带正文的：正文大、写得慢，和新消息排在一起会让人人都搜不到新内容。

// QueueText 是补文件正文的队列的短名。
const QueueText = "search.index_text"

// textBatch 是一批最多几个补正文的任务。正文都很大时轮不到的要重新排队，取太多没有用。
const textBatch = 50

// KindFile 是把文件连同正文写进索引的任务：正文抽取好以后，和先写了不带正文的以后。
var KindFile = task.Kind{Name: "search.index_file", Queue: QueueText, Summary: func(p []byte) string {
	var j fileJob
	_ = json.Unmarshal(p, &j)
	switch {
	case j.Blob != "":
		return "blob " + j.Blob
	case len(j.Files) == 1 && len(j.Entries) == 0:
		return "文件 " + strconv.FormatInt(j.Files[0], 10)
	case len(j.Entries) == 1 && len(j.Files) == 0:
		return "目录项 " + strconv.FormatInt(j.Entries[0], 10)
	}
	return fmt.Sprintf("%d 个文件", len(j.Files)+len(j.Entries))
}}

// fileJob 是引用一个 blob 的全部文件，或者点名的几个。
type fileJob struct {
	Blob  string `json:"blob,omitempty"`  // blob ID，32 位十六进制
	After int64  `json:"after,omitempty"` // 上一段做到这一个
	Space bool   `json:"space,omitempty"` // 聊天文件做完了，After 是文件库的

	Files   []int64 `json:"files,omitempty"`   // 聊天的文件记录
	Entries []int64 `json:"entries,omitempty"` // 文件库的目录项
	Revs    []int64 `json:"revs,omitempty"`    // Entries 各自排队时的修订号；后来又改过的不用做，那次自己会排
	Since   int64   `json:"since,omitempty"`   // 重新排队的：最早那次的时间，见 task.Since
}

// TextReady 在记下抽取结果的事务里安排更新文件索引和知识库，接在 file.Config.OnText 上。没有正文的，知识库也要记下原因。
func TextReady(ctx context.Context, q *db.Queries, blob file.BlobID, found bool) error {
	if in, err := q.BlobInSpaces(ctx, blob[:]); err != nil {
		return err
	} else if in {
		if _, err := task.EnqueueTo(ctx, q, KindKB, kbJob{Blob: hex.EncodeToString(blob[:])}, time.Now()); err != nil {
			return err
		}
	}
	if !found {
		return nil
	}
	_, err := task.EnqueueTo(ctx, q, KindFile, fileJob{Blob: hex.EncodeToString(blob[:])}, time.Now())
	return err
}

// Texts 读抽取好的正文（file.Service 实现）。
type Texts interface {
	ReadText(id file.BlobID, wrapped []byte, size int64) (string, error)
	QueueText(ctx context.Context, id file.BlobID, name string) (bool, error)
}

const (
	filePage  = 200      // 同一内容被很多会话引用时，一次取几条记录
	bulkBytes = 20 << 20 // 一次批量写入编码后大约到这么多就发出去；Elasticsearch 默认最多收 100 MB
	bulkDocs  = 2000     // 很小的也最多攒这么多份
)

// msgFiles 加上这些消息里的文件；texts 为 nil 时不带正文。
func (s *Indexer) msgFiles(ctx context.Context, b *batch, msgTasks map[string][]int, msgIDs [][]byte, texts *textCache) error {
	if len(msgIDs) == 0 {
		return nil
	}
	rows, err := s.q.FilesToIndexByMsgs(ctx, msgIDs)
	if err != nil {
		return fmt.Errorf("读要建索引的文件：%w", err)
	}
	for _, r := range rows {
		b.add(fileDocument(db.FilesToIndexByBlobRow(r), texts), msgTasks[string(r.MsgID)]...)
	}
	return nil
}

// textJob 是第 owner 个任务。
type textJob struct {
	fileJob
	blob  []byte
	owner int
}

// handleTexts 写带正文的文件文档。
func (s *Indexer) handleTexts(ctx context.Context, tasks []*task.Task) ([]error, error) {
	b := &batch{tasks: tasks, errs: make([]error, len(tasks)), many: map[int]bool{}, texts: true}
	if err := s.loadTexts(ctx, b); err != nil {
		return nil, err
	}
	return s.finish(ctx, b)
}

// loadTexts 加上补正文任务的文件。整批一份额度，轮不到的重新排队，排在只做了一段的前面，这样都轮得到。
// 正文到要写的时候才读，免得一批文件的正文同时占着内存。
func (s *Indexer) loadTexts(ctx context.Context, b *batch) error {
	var jobs, wait []textJob
	for i, t := range b.tasks {
		j := textJob{owner: i}
		if b.errs[i] = t.Decode(&j.fileJob); b.errs[i] != nil {
			continue
		}
		var err error
		if j.blob, err = hex.DecodeString(j.Blob); err != nil || j.Blob != "" && len(j.blob) != len(file.BlobID{}) || j.Blob == "" && len(j.Files)+len(j.Entries) == 0 {
			b.errs[i] = task.Permanent(errors.New("search: 补正文任务的内容不对"))
			continue
		}
		b.many[i] = len(j.Files)+len(j.Entries) > 1
		jobs = append(jobs, j)
	}
	texts := &textCache{texts: s.texts}
	if err := s.quota.split(len(jobs), 0, func(k int, left *quota) error {
		switch j := jobs[k]; {
		case left.used():
			wait = append(wait, j)
			return nil
		case j.Blob == "":
			return s.namedFiles(ctx, b, j, left, texts)
		default:
			return s.blobFiles(ctx, b, j, left, texts)
		}
	}); err != nil {
		return err
	}
	cut := b.rest
	b.rest = nil
	for _, j := range wait {
		b.later(KindFile, j.fileJob, []int{j.owner})
	}
	b.rest = append(b.rest, cut...)
	return nil
}

// namedFiles 加上任务点名的文件。已经删掉的不用管，删除自己会安排。
func (s *Indexer) namedFiles(ctx context.Context, b *batch, j textJob, left *quota, texts *textCache) error {
	var late fileJob // 轮不到的
	if len(j.Files) > 0 {
		rows, err := s.q.FilesToIndex(ctx, j.Files)
		if err != nil {
			return fmt.Errorf("读要建索引的文件：%w", err)
		}
		for _, r := range rows {
			if left.used() {
				late.Files = append(late.Files, r.ID)
				continue
			}
			left.take(addFile(b, db.FilesToIndexByBlobRow(r), texts, j.owner))
		}
	}
	if len(j.Entries) > 0 {
		rows, err := s.q.EntriesToIndex(ctx, j.Entries)
		if err != nil {
			return fmt.Errorf("读要建索引的目录项：%w", err)
		}
		revs := map[int64]int64{}
		if len(j.Revs) == len(j.Entries) {
			for i, id := range j.Entries {
				revs[id] = j.Revs[i]
			}
		}
		w := fileEntries(b, texts)
		for _, r := range rows {
			rev, known := revs[r.ID]
			if known && r.Rev > rev {
				continue
			}
			if left.used() {
				if late.Entries = append(late.Entries, r.ID); known {
					late.Revs = append(late.Revs, rev)
				}
				continue
			}
			size, err := w.file(r, []int{j.owner})
			if err != nil {
				return err
			}
			left.take(size)
		}
	}
	if len(late.Files)+len(late.Entries) > 0 {
		b.later(KindFile, late, []int{j.owner})
	}
	return nil
}

// addFile 加上一个聊天文件，返回要写多少字节正文。
func addFile(b *batch, r db.FilesToIndexByBlobRow, texts *textCache, owner int) int64 {
	if d := fileDocument(r, texts); b.add(d, owner) && d.load != nil {
		return r.TextSize.Int64
	}
	return 0
}

// blobFiles 加上引用这个 blob 的文件，先是聊天的，再是文件库的。
func (s *Indexer) blobFiles(ctx context.Context, b *batch, j textJob, left *quota, texts *textCache) error {
	if !j.Space {
		after, done, err := pages(j.After, left, func(after int64) ([]db.FilesToIndexByBlobRow, error) {
			return s.q.FilesToIndexByBlob(ctx, db.FilesToIndexByBlobParams{BlobID: j.blob, AfterID: after, Limit: filePage})
		}, func(r db.FilesToIndexByBlobRow) (int64, int64, error) {
			return r.ID, addFile(b, r, texts, j.owner), nil
		})
		if err != nil {
			return err
		}
		if !done {
			b.later(KindFile, fileJob{Blob: j.Blob, After: after}, []int{j.owner})
			return nil
		}
		j.After = 0
	}
	after, done, err := s.entriesOfBlob(ctx, j.blob, j.After, left, fileEntries(b, texts), j.owner)
	if err == nil && !done {
		b.later(KindFile, fileJob{Blob: j.Blob, After: after, Space: true}, []int{j.owner})
	}
	return err
}

// fileVersion 是文件文档的版本，随内容只增：只有文件名是 1，有了正文加 1，撤回后加 2。
func fileVersion(recalled, text bool) int64 {
	v := int64(1)
	if recalled {
		v += 2
	}
	if text {
		v++
	}
	return v
}

// fileDocument 是一个聊天文件的索引文档；texts 为 nil 时不带正文。
func fileDocument(r db.FilesToIndexByBlobRow, texts *textCache) document {
	full := r.TextID.Valid && texts != nil
	body := obj{"scope": protocol.SearchFileScopeChat, "file_id": r.ID, "conv_id": r.ConvID.Int64, "msg_id": msgID(r.MsgID), "seq": r.Seq,
		"sender_kind": r.SenderKind, "sender_id": r.SenderID, "at": r.CreatedAt.UnixMilli(), "recalled": r.RecalledAt.Valid, "name": clean(r.Name)}
	d := document{family: files, at: r.CreatedAt, id: strconv.FormatInt(r.ID, 10), body: body,
		version: fileVersion(r.RecalledAt.Valid, full), bare: r.TextID.Valid && !full}
	if full {
		d.load = texts.field(r.TextID.String, r.TextDek.String, r.TextSize.Int64)
	}
	return d
}

// textCache 留着最近读的一份正文：同一内容的多条文件记录是挨着写的。
type textCache struct {
	texts Texts
	id    file.BlobID
	text  string
}

// field 是补进文档的 text 字段：整份正文，不分页。
func (c *textCache) field(id, wrapped string, size int64) func() (obj, error) {
	return func() (obj, error) {
		t, err := c.get(file.BlobID([]byte(id)), []byte(wrapped), size)
		return obj{"text": strings.ReplaceAll(t, string(file.PageEnd), "\n")}, err
	}
}

func (c *textCache) get(id file.BlobID, wrapped []byte, size int64) (string, error) {
	if c.id == id {
		return c.text, nil
	}
	t, err := c.texts.ReadText(id, wrapped, size)
	if err != nil {
		return "", fmt.Errorf("读抽取好的正文：%w", err)
	}
	c.id, c.text = id, plain(t, "\n\t"+string(file.PageEnd))
	return c.text, nil
}
